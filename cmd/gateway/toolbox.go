package main

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jerryjuche/padi/internal/gateway/connectors"
	"github.com/jerryjuche/padi/internal/gateway/mcp"
)

// toolDef is one tool advertised to the router. Mutating is decided from the
// vendor tool name, so a read stays a read even when it is advertised with a
// connector prefix.
type toolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Mutating    bool
}

// toolOutcome is what the model sees after one call. A failed call is data, not
// a transport error, so the model can tell the owner what happened.
type toolOutcome struct {
	Text    string
	IsError bool
}

// toolProvider hands a repo-free conversation the owner's connected connectors.
// Everything runs on the gateway: no container, no clone and no vendor token
// ever reaches the model.
type toolProvider interface {
	// Tools returns what the model can call, every connector the owner has
	// connected, and the ones that are connected but could not list their
	// tools. The last two are separate so the model can say "GitHub is
	// connected but its token was rejected" instead of "nothing is connected".
	Tools(ctx context.Context, chatID int64) ([]toolDef, []string, []string)
	Call(ctx context.Context, chatID int64, name string, args json.RawMessage) toolOutcome
}

const (
	toolListTimeout = 12 * time.Second
	toolCallTimeout = 60 * time.Second
	// maxHostTools caps what one prompt can advertise. A vendor with hundreds of
	// tools would otherwise crowd out the conversation itself.
	maxHostTools = 48
	toolCacheTTL = 5 * time.Minute
)

// hostTools adapts the connector service into a tool provider for direct chat.
// Tool lists are cached briefly, because every turn would otherwise pay one
// tools/list round trip per connector.
type hostTools struct {
	svc *connectors.Service

	mu    sync.Mutex
	cache map[int64]toolCache
}

type toolCache struct {
	at     time.Time
	defs   []toolDef
	conns  []string
	broken []string
	// slugOf maps the model-facing tool name back to the connector that
	// advertised it, and bare to the vendor's own tool name.
	slugOf map[string]string
	bare   map[string]string
}

// Tools lists the tools of every connected connector. A connector that cannot
// list its tools is not advertised, so the model never claims a capability the
// gateway cannot deliver.
func (h *hostTools) Tools(ctx context.Context, chatID int64) ([]toolDef, []string, []string) {
	if h == nil || h.svc == nil || !h.svc.Ready() {
		return nil, nil, nil
	}
	if entry, ok := h.cached(chatID); ok {
		return entry.defs, entry.conns, entry.broken
	}
	list, err := h.svc.List(ctx, chatID)
	if err != nil {
		log.Printf("gateway: list connectors: %s", scrubForUser(err))
		return nil, nil, nil
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Slug < list[j].Slug })

	listCtx, cancel := context.WithTimeout(ctx, toolListTimeout)
	defer cancel()

	type offered struct {
		slug string
		tool mcp.Tool
	}
	var all []offered
	var conns, broken []string
	for _, c := range list {
		if strings.TrimSpace(c.MCPURL) == "" {
			continue
		}
		// Counted as connected before the call, because a connector whose
		// token expired is still connected; only its tools are missing.
		conns = append(conns, c.DisplayName)
		tools, err := h.svc.ListTools(listCtx, chatID, c.Slug)
		if err != nil {
			log.Printf("gateway: %s tools/list: %s", c.Slug, scrubForUser(err))
			broken = append(broken, c.DisplayName)
			continue
		}
		for _, t := range tools {
			if strings.TrimSpace(t.Name) == "" {
				continue
			}
			all = append(all, offered{slug: c.Slug, tool: t})
		}
	}

	counts := make(map[string]int, len(all))
	for _, o := range all {
		counts[o.tool.Name]++
	}
	entry := toolCache{
		at:     time.Now(),
		conns:  conns,
		broken: broken,
		slugOf: make(map[string]string, len(all)),
		bare:   make(map[string]string, len(all)),
	}
	for _, o := range all {
		if len(entry.defs) >= maxHostTools {
			break
		}
		name := o.tool.Name
		if counts[name] > 1 {
			// Two vendors exposing "get_file" must stay distinguishable in a
			// tool call, so a collision qualifies every name with its slug.
			name = o.slug + "__" + name
		}
		if _, taken := entry.slugOf[name]; taken {
			continue
		}
		schema := o.tool.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		entry.defs = append(entry.defs, toolDef{
			Name:        name,
			Description: o.tool.Description,
			Schema:      schema,
			Mutating:    mcp.Mutating(o.tool.Name),
		})
		entry.slugOf[name] = o.slug
		entry.bare[name] = o.tool.Name
	}
	h.remember(chatID, entry)
	return entry.defs, entry.conns, entry.broken
}

// Call routes one model tool call to the connector that advertised it. The
// gateway holds the token, so the arguments are all the model supplies.
func (h *hostTools) Call(ctx context.Context, chatID int64, name string, args json.RawMessage) toolOutcome {
	if h == nil || h.svc == nil || !h.svc.Ready() {
		return toolOutcome{Text: "connectors are not configured on this gateway", IsError: true}
	}
	entry, ok := h.cached(chatID)
	if !ok {
		h.Tools(ctx, chatID)
		entry, ok = h.cached(chatID)
	}
	if !ok {
		return toolOutcome{Text: "no connector tools are connected", IsError: true}
	}
	slug, ok := entry.slugOf[name]
	if !ok {
		return toolOutcome{Text: "unknown tool " + name, IsError: true}
	}
	bare := entry.bare[name]
	callCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	result, err := h.svc.CallTool(callCtx, chatID, slug, bare, args)
	if err != nil {
		log.Printf("gateway: %s %s: %s", slug, bare, scrubForUser(err))
		return toolOutcome{Text: slug + ": " + err.Error(), IsError: true}
	}
	return toolOutcome{Text: result.Text, IsError: result.IsError}
}

func (h *hostTools) cached(chatID int64) (toolCache, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[chatID]
	if !ok || time.Since(entry.at) > toolCacheTTL {
		return toolCache{}, false
	}
	return entry, true
}

// Invalidate drops one chat's cached tool list. A connect or a disconnect has
// to show up on the next turn, not after the 5-minute cache expires.
func (h *hostTools) Invalidate(chatID int64) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.cache, chatID)
}

func (h *hostTools) remember(chatID int64, entry toolCache) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cache == nil {
		h.cache = make(map[int64]toolCache)
	}
	h.cache[chatID] = entry
}
