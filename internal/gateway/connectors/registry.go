package connectors

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Auth types supported by the registry.
const (
	AuthDeviceFlow = "device_flow"
	AuthOAuthPKCE  = "oauth2_pkce"
	AuthBearer     = "bearer_token"
)

// Entry pre-registers one official remote Streamable HTTP MCP server.
type Entry struct {
	Slug         string   `yaml:"slug"`
	DisplayName  string   `yaml:"display_name"`
	MCPURL       string   `yaml:"mcp_url"`
	AuthType     string   `yaml:"auth_type"`
	Scopes       []string `yaml:"scopes"`
	ClientID     string   `yaml:"client_id"`
	AuthorizeURL string   `yaml:"authorize_url"`
	TokenURL     string   `yaml:"token_url"`
	DeviceURL    string   `yaml:"device_code_url"`
}

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

// Registry is an ordered, validated set of connectors.
type Registry struct {
	entries map[string]Entry
	order   []string
}

type registryFile struct {
	Connectors []Entry `yaml:"connectors"`
}

// DefaultRegistry is the built-in list from the specification.
func DefaultRegistry() *Registry {
	r := &Registry{entries: map[string]Entry{}}
	for _, e := range []Entry{
		{Slug: "github", DisplayName: "GitHub", MCPURL: "https://api.githubcopilot.com/mcp/", AuthType: AuthDeviceFlow},
		{Slug: "supabase", DisplayName: "Supabase", MCPURL: "https://mcp.supabase.com/mcp", AuthType: AuthOAuthPKCE},
		{Slug: "canva", DisplayName: "Canva", MCPURL: "https://mcp.canva.com/mcp", AuthType: AuthOAuthPKCE},
		{Slug: "slack", DisplayName: "Slack", MCPURL: "", AuthType: AuthOAuthPKCE},
		{Slug: "gmail", DisplayName: "Gmail", MCPURL: "", AuthType: AuthOAuthPKCE, Scopes: []string{"gmail.readonly", "gmail.compose"}},
	} {
		_ = r.Add(e)
	}
	return r
}

// LoadRegistry reads config/connectors.yaml. A missing file keeps the built-in
// defaults so a fresh checkout still starts.
func LoadRegistry(path string) (*Registry, error) {
	r := DefaultRegistry()
	if strings.TrimSpace(path) == "" {
		return r, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return r, nil
		}
		return nil, fmt.Errorf("connectors: read registry %s: %w", path, err)
	}
	var file registryFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && err != io.EOF {
		return nil, fmt.Errorf("connectors: parse registry %s: %w", path, err)
	}
	for _, e := range file.Connectors {
		if err := r.Add(e); err != nil {
			return nil, fmt.Errorf("connectors: registry %s: %w", path, err)
		}
	}
	return r, nil
}

// Add validates and stores one entry, replacing an existing slug.
func (r *Registry) Add(e Entry) error {
	e.Slug = strings.ToLower(strings.TrimSpace(e.Slug))
	if !slugPattern.MatchString(e.Slug) {
		return fmt.Errorf("invalid slug %q", e.Slug)
	}
	if e.DisplayName == "" {
		e.DisplayName = strings.ToUpper(e.Slug[:1]) + e.Slug[1:]
	}
	switch e.AuthType {
	case AuthDeviceFlow, AuthOAuthPKCE, AuthBearer:
	default:
		return fmt.Errorf("%s: invalid auth_type %q", e.Slug, e.AuthType)
	}
	if e.MCPURL != "" {
		u, err := url.Parse(e.MCPURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%s: mcp_url must be an http(s) URL", e.Slug)
		}
	}
	if r.entries == nil {
		r.entries = map[string]Entry{}
	}
	if _, exists := r.entries[e.Slug]; !exists {
		r.order = append(r.order, e.Slug)
	}
	r.entries[e.Slug] = e
	return nil
}

// Get returns one entry.
func (r *Registry) Get(slug string) (Entry, bool) {
	if r == nil {
		return Entry{}, false
	}
	e, ok := r.entries[strings.ToLower(strings.TrimSpace(slug))]
	return e, ok
}

// List returns entries in registration order.
func (r *Registry) List() []Entry {
	if r == nil {
		return nil
	}
	out := make([]Entry, 0, len(r.order))
	for _, slug := range r.order {
		out = append(out, r.entries[slug])
	}
	return out
}
