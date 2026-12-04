package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jerryjuche/padi/internal/gateway/mcp"
)

// refreshWindow renews a token slightly before it expires so a call never
// races the deadline.
const refreshWindow = 2 * time.Minute

// Service ties the vault, store, registry and OAuth flows together.
type Service struct {
	Vault    *Vault
	Store    *Store
	Registry *Registry
	GitHub   *DeviceFlow
	HTTP     *http.Client
	Now      func() time.Time
	// OAuthRedirect is the public callback the provider will hit, e.g.
	// https://<API_DOMAIN>/oauth/callback.
	OAuthRedirect string
	// Static holds host-provided bearer tokens by slug. GitHub's hosted MCP
	// accepts a personal access token and answers a device-flow user token
	// with HTTP 400, so a PAT from the host environment is the only path that
	// works there. A static token wins over a stored one.
	Static map[string]string
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) client() *http.Client {
	if s != nil && s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 45 * time.Second}
}

// Ready reports whether the service can store credentials.
func (s *Service) Ready() bool {
	return s != nil && s.Vault != nil && s.Store != nil
}

// SaveToken seals and stores a freshly issued token.
func (s *Service) SaveToken(ctx context.Context, chatID int64, e Entry, tok Token) error {
	if !s.Ready() {
		return errors.New("connectors: vault is not configured")
	}
	access, err := s.Vault.Seal([]byte(tok.AccessToken))
	if err != nil {
		return err
	}
	refresh, err := s.Vault.Seal([]byte(tok.RefreshToken))
	if err != nil {
		return err
	}
	scopes := strings.Join(e.Scopes, " ")
	if tok.Scope != "" {
		scopes = tok.Scope
	}
	return s.Store.Upsert(ctx, Connector{
		ChatID: chatID, Slug: e.Slug, DisplayName: e.DisplayName,
		MCPURL: e.MCPURL, AuthType: e.AuthType, Scopes: scopes,
		Access: access, Refresh: refresh, ExpiresAt: tok.ExpiresAt(s.now()),
	})
}

// SaveBearer stores a static API key for a bearer-token MCP.
func (s *Service) SaveBearer(ctx context.Context, chatID int64, e Entry, key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("connectors: empty API key")
	}
	return s.SaveToken(ctx, chatID, e, Token{AccessToken: key, TokenType: "Bearer"})
}

// List returns the chat's connectors without exposing token bytes. A
// host-provided token appears exactly like a stored one, so every caller lists
// a connector it can actually use.
func (s *Service) List(ctx context.Context, chatID int64) ([]Connector, error) {
	if s == nil {
		return nil, errors.New("connectors: not configured")
	}
	var stored []Connector
	var disabled map[string]bool
	if s.Ready() {
		var err error
		stored, err = s.Store.List(ctx, chatID)
		if err != nil {
			return nil, err
		}
		disabled, err = s.Store.Disabled(ctx, chatID)
		if err != nil {
			return nil, err
		}
	} else if len(s.Static) == 0 {
		return nil, errors.New("connectors: vault is not configured")
	}
	list := mergeStatic(stored, disabled, s.Static, s.Registry)
	for i := range list {
		list[i] = enrich(list[i], s.Registry)
	}
	return list, nil
}

// enrich fills fields a stored row may have lost from the registry. Disconnect
// used to blank display_name and mcp_url for a host-provided token; Enable then
// only flipped the flag, so the connector looked enabled in the database but
// hostTools skipped it for having no endpoint and chat was told nothing was
// connected. Registry data is the source of truth for those fields.
func enrich(c Connector, reg *Registry) Connector {
	if reg != nil {
		if e, ok := reg.Get(c.Slug); ok {
			if strings.TrimSpace(c.DisplayName) == "" {
				c.DisplayName = e.DisplayName
			}
			if strings.TrimSpace(c.MCPURL) == "" {
				c.MCPURL = e.MCPURL
			}
			if strings.TrimSpace(c.AuthType) == "" {
				c.AuthType = e.AuthType
			}
		}
	}
	if strings.TrimSpace(c.DisplayName) == "" && c.Slug != "" {
		c.DisplayName = strings.ToUpper(c.Slug[:1]) + c.Slug[1:]
	}
	return c
}

// mergeStatic adds the host-provided tokens to the stored connectors. A slug
// the owner disconnected is skipped: its token lives in the host environment,
// so deleting the row alone would put it straight back on the next list.
func mergeStatic(stored []Connector, disabled map[string]bool, static map[string]string, reg *Registry) []Connector {
	out := append([]Connector(nil), stored...)
	seen := make(map[string]bool, len(out))
	for _, c := range out {
		seen[c.Slug] = true
	}
	slugs := make([]string, 0, len(static))
	for slug := range static {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		if seen[slug] || disabled[slug] {
			continue
		}
		out = append(out, staticConnector(slug, reg))
	}
	return out
}

// staticConnector describes a connector authenticated by the host environment.
// The registry supplies its display name and endpoint.
func staticConnector(slug string, reg *Registry) Connector {
	c := Connector{Slug: slug, AuthType: AuthBearer, DisplayName: strings.ToUpper(slug[:1]) + slug[1:]}
	if reg != nil {
		if e, ok := reg.Get(slug); ok {
			if e.DisplayName != "" {
				c.DisplayName = e.DisplayName
			}
			c.MCPURL = e.MCPURL
		}
	}
	return c
}

// staticConnector keeps the method shape for the access-token path.
func (s *Service) staticConnector(slug string) Connector {
	if s == nil {
		return staticConnector(slug, nil)
	}
	return staticConnector(slug, s.Registry)
}

// Disconnect switches one connector off for this chat. A host-provided token
// has no row to delete, so it is marked disabled instead; otherwise the same
// token reappears on the next /connector and the disconnect looks ignored.
func (s *Service) Disconnect(ctx context.Context, chatID int64, slug string) error {
	if !s.Ready() {
		return errors.New("connectors: vault is not configured")
	}
	return s.Store.Disable(ctx, chatID, slug)
}

// Enable switches a connector back on after a Disconnect. It only flips the
// flag; the credential stays wherever it already lives.
func (s *Service) Enable(ctx context.Context, chatID int64, slug string) error {
	if !s.Ready() {
		return errors.New("connectors: vault is not configured")
	}
	return s.Store.Enable(ctx, chatID, slug)
}

// AccessToken returns a usable plaintext token, refreshing it in place when it
// is close to expiry. The refreshed token is re-sealed before the call returns.
func (s *Service) AccessToken(ctx context.Context, chatID int64, slug string) (Connector, string, error) {
	if s == nil {
		return Connector{}, "", errors.New("connectors: not configured")
	}
	if token := strings.TrimSpace(s.Static[slug]); token != "" {
		if s.Ready() {
			off, err := s.Store.Disabled(ctx, chatID)
			if err != nil {
				return Connector{}, "", err
			}
			if off[slug] {
				return Connector{}, "", fmt.Errorf("connectors: %s is disconnected", slug)
			}
		}
		return s.staticConnector(slug), token, nil
	}
	if !s.Ready() {
		return Connector{}, "", errors.New("connectors: vault is not configured")
	}
	c, err := s.Store.Get(ctx, chatID, slug)
	if err != nil {
		return Connector{}, "", err
	}
	plain, err := s.Vault.Open(c.Access)
	if err != nil {
		return Connector{}, "", err
	}
	token := string(plain)
	if token == "" {
		return Connector{}, "", fmt.Errorf("connectors: %s has no access token", slug)
	}
	if c.ExpiresAt == nil || s.now().Add(refreshWindow).Before(*c.ExpiresAt) {
		return c, token, nil
	}
	refreshPlain, err := s.Vault.Open(c.Refresh)
	if err != nil {
		return Connector{}, "", err
	}
	if len(refreshPlain) == 0 {
		return c, token, nil
	}
	entry, _ := s.Registry.Get(slug)
	var renewed Token
	switch c.AuthType {
	case AuthDeviceFlow:
		if s.GitHub == nil {
			return c, token, nil
		}
		renewed, err = s.GitHub.Refresh(ctx, string(refreshPlain))
	case AuthOAuthPKCE:
		oauth := &OAuth{Entry: entry, RedirectURL: s.OAuthRedirect, HTTP: s.client()}
		renewed, err = oauth.Refresh(ctx, string(refreshPlain))
	default:
		return c, token, nil
	}
	if err != nil {
		// A failed refresh must not silently downgrade to an expired token.
		return Connector{}, "", fmt.Errorf("connectors: refresh %s: %w", slug, err)
	}
	if err := s.SaveTokenRefresh(ctx, chatID, c, renewed); err != nil {
		return Connector{}, "", err
	}
	return c, renewed.AccessToken, nil
}

// SaveTokenRefresh keeps the connector row but replaces its tokens.
func (s *Service) SaveTokenRefresh(ctx context.Context, chatID int64, c Connector, tok Token) error {
	access, err := s.Vault.Seal([]byte(tok.AccessToken))
	if err != nil {
		return err
	}
	refresh, err := s.Vault.Seal([]byte(tok.RefreshToken))
	if err != nil {
		return err
	}
	return s.Store.SetTokens(ctx, chatID, c.Slug, access, refresh, tok.ExpiresAt(s.now()))
}

// ListTools asks the vendor MCP for its tool list and narrows the advertised
// tools to names the hub can classify.
func (s *Service) ListTools(ctx context.Context, chatID int64, slug string) ([]mcp.Tool, error) {
	c, token, err := s.AccessToken(ctx, chatID, slug)
	if err != nil {
		return nil, err
	}
	raw, err := s.rpc(ctx, c, token, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Tools []mcp.Tool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("connectors: %s tools/list decode: %w", slug, err)
	}
	for i := range payload.Tools {
		if payload.Tools[i].InputSchema == nil {
			payload.Tools[i].InputSchema = json.RawMessage(`{"type":"object"}`)
		}
	}
	return payload.Tools, nil
}

// CallTool proxies one tools/call to the vendor and flattens its content.
func (s *Service) CallTool(ctx context.Context, chatID int64, slug, name string, args json.RawMessage) (mcp.ToolResult, error) {
	c, token, err := s.AccessToken(ctx, chatID, slug)
	if err != nil {
		return mcp.ToolResult{}, err
	}
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = json.RawMessage(args)
	}
	raw, err := s.rpc(ctx, c, token, "tools/call", params)
	if err != nil {
		return mcp.ToolResult{}, err
	}
	return flatten(raw), nil
}

// withProtocol adds the protocol-version metadata every Streamable HTTP MCP
// request must carry. GitHub's hosted server rejects a request that has the
// version only in the HTTP header with HTTP 400 ("missing or invalid _meta
// field io.modelcontextprotocol/protocolVersion"). The map is reused so a
// tools/call keeps its name and arguments.
func withProtocol(params any) map[string]any {
	out, _ := params.(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	meta, _ := out["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
		out["_meta"] = meta
	}
	meta["io.modelcontextprotocol/protocolVersion"] = mcp.ProtocolVersion
	return out
}

// rpc sends one stateless JSON-RPC request upstream with the owner's token.
func (s *Service) rpc(ctx context.Context, c Connector, token, method string, params any) (json.RawMessage, error) {
	endpoint := strings.TrimSpace(c.MCPURL)
	if endpoint == "" {
		return nil, fmt.Errorf("connectors: %s has no MCP endpoint", c.Slug)
	}
	payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	payload["params"] = withProtocol(params)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("connectors: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("connectors: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("connectors: %s: %w", c.Slug, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("connectors: %s read: %w", c.Slug, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("connectors: %s rejected the stored token; reconnect it", c.Slug)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The vendor explains a rejection in the body; without it a bare
		// status code sends the owner hunting for a token problem that may
		// not exist (GitHub answers 400, not 401, to a token it cannot use).
		return nil, fmt.Errorf("connectors: %s HTTP %d: %s", c.Slug, resp.StatusCode, briefError(raw))
	}
	return decodeRPC(raw, resp.Header.Get("Content-Type"))
}

// decodeRPC accepts either a plain JSON-RPC response or an event stream. The
// stream is read to the last complete data frame, which is the one carrying
// the result.
func decodeRPC(raw []byte, contentType string) (json.RawMessage, error) {
	type envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	parse := func(chunk []byte) (json.RawMessage, error, bool) {
		var env envelope
		if err := json.Unmarshal(chunk, &env); err != nil {
			return nil, nil, false
		}
		if env.Error != nil {
			return nil, fmt.Errorf("connectors: upstream error %d: %s", env.Error.Code, env.Error.Message), true
		}
		if len(env.Result) == 0 {
			return nil, nil, false
		}
		return env.Result, nil, true
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		var last json.RawMessage
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" || data == "[DONE]" {
				continue
			}
			if result, err, ok := parse([]byte(data)); ok {
				if err != nil {
					return nil, err
				}
				last = result
			}
		}
		if len(last) == 0 {
			return nil, errors.New("connectors: upstream stream carried no result")
		}
		return last, nil
	}
	result, err, ok := parse(raw)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("connectors: upstream returned no result")
	}
	return result, nil
}

// flatten turns an MCP tools/call result into one text payload.
func flatten(raw json.RawMessage) mcp.ToolResult {
	var payload struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil && len(payload.Content) > 0 {
		var b strings.Builder
		for _, part := range payload.Content {
			if part.Type == "text" && part.Text != "" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(part.Text)
			}
		}
		if b.Len() > 0 {
			return mcp.ToolResult{Text: b.String(), IsError: payload.IsError}
		}
	}
	compact := strings.TrimSpace(string(raw))
	if len(compact) > 20000 {
		compact = compact[:20000] + "…"
	}
	return mcp.ToolResult{Text: compact}
}
