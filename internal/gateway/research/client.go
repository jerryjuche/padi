// Package research is the gateway-side client for the hardened research API
// that already runs in egress-proxy. The gateway never dials the public
// internet itself: every lookup goes through the same SSRF-guarded fetcher
// that session containers use, and the gateway holds no search-provider key.
package research

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Result is one search hit.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Page is one fetched document, already reduced to clean text by the proxy.
type Page struct {
	URL       string    `json:"url"`
	FinalURL  string    `json:"final_url"`
	Status    int       `json:"status"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Truncated bool      `json:"truncated"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Errors returned to callers. Refused means the URL tripped the safety guard;
// it is not a transient failure and must not be retried.
var (
	ErrDisabled    = errors.New("research: not configured")
	ErrUnavailable = errors.New("research: search unavailable")
	ErrRefused     = errors.New("research: refused by safety limits")
)

// Client talks to egress-proxy's /v1/research API.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// New builds a client. An empty base URL disables research without breaking
// gateway startup.
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 40 * time.Second},
	}
}

// Enabled reports whether a proxy URL and token are configured.
func (c *Client) Enabled() bool {
	return c != nil && c.BaseURL != "" && c.Token != ""
}

func (c *Client) call(ctx context.Context, path string, payload any, out any) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("research: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("research: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 40 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("research: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("research: read: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotImplemented:
		return ErrUnavailable
	case http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrRefused, problemText(raw, "blocked"))
	case http.StatusUnauthorized:
		return fmt.Errorf("research: proxy rejected the research token")
	case http.StatusTooManyRequests:
		return fmt.Errorf("research: rate limit reached")
	default:
		return fmt.Errorf("research: HTTP %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("research: decode: %w", err)
	}
	return nil
}

func problemText(raw []byte, fallback string) string {
	var p struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &p) == nil && p.Code != "" {
		return p.Code
	}
	return fallback
}

// Search runs one web search. n is capped at 10 to keep tool output readable.
func (c *Client) Search(ctx context.Context, query string, n int) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("research: empty query")
	}
	if n <= 0 || n > 10 {
		n = 6
	}
	var out []Result
	if err := c.call(ctx, "/v1/research/search", map[string]any{"query": query, "n": n}, &out); err != nil {
		return nil, err
	}
	// Belt and braces: the proxy already drops unsafe URLs, but the gateway
	// refuses anything that is not plain http(s) before showing it to a model.
	kept := make([]Result, 0, len(out))
	for _, r := range out {
		if !safeURL(r.URL) {
			continue
		}
		kept = append(kept, r)
	}
	if len(kept) == 0 {
		return nil, ErrUnavailable
	}
	return kept, nil
}

// Fetch retrieves one page as clean text.
func (c *Client) Fetch(ctx context.Context, rawURL string) (Page, error) {
	if !safeURL(rawURL) {
		return Page{}, fmt.Errorf("%w: scheme", ErrRefused)
	}
	var page Page
	if err := c.call(ctx, "/v1/research/fetch", map[string]any{"url": rawURL}, &page); err != nil {
		return Page{}, err
	}
	return page, nil
}

func safeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return true
	default:
		return false
	}
}
