package connectors

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Sentinel errors shared by the device flow and PKCE intake.
var (
	ErrPending      = errors.New("connectors: authorization pending")
	ErrSlowDown     = errors.New("connectors: slow down")
	ErrCodeExpired  = errors.New("connectors: code expired")
	ErrAccessDenied = errors.New("connectors: access denied")
	ErrUnknownState = errors.New("connectors: unknown or expired oauth state")
)

// PKCE is one S256 verifier/challenge pair.
type PKCE struct {
	Verifier  string
	Challenge string
}

// NewPKCE generates a 43-character verifier and its S256 challenge.
func NewPKCE() (PKCE, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return PKCE{}, fmt.Errorf("connectors: pkce: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	return PKCE{Verifier: verifier, Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

// OAuth performs the authorization-code + PKCE exchange for one provider.
type OAuth struct {
	Entry       Entry
	RedirectURL string
	HTTP        *http.Client
}

func (o *OAuth) client() *http.Client {
	if o != nil && o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// Configured reports whether the provider has the endpoints and client id the
// flow needs. Canva and Slack ship without a client id until the owner
// registers an app, so the card says so instead of failing mid-flow.
func (o *OAuth) Configured() bool {
	return o != nil && o.Entry.ClientID != "" && o.Entry.AuthorizeURL != "" && o.Entry.TokenURL != ""
}

// AuthURL builds the consent URL and the PKCE pair that must be kept server
// side until the callback arrives.
func (o *OAuth) AuthURL(state string) (string, PKCE, error) {
	if !o.Configured() {
		return "", PKCE{}, fmt.Errorf("connectors: %s needs a client_id, authorize_url and token_url", o.Entry.Slug)
	}
	if o.RedirectURL == "" {
		return "", PKCE{}, errors.New("connectors: oauth redirect URL is not configured")
	}
	pkce, err := NewPKCE()
	if err != nil {
		return "", PKCE{}, err
	}
	u, err := url.Parse(o.Entry.AuthorizeURL)
	if err != nil {
		return "", PKCE{}, fmt.Errorf("connectors: authorize_url: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", o.Entry.ClientID)
	q.Set("redirect_uri", o.RedirectURL)
	q.Set("state", state)
	q.Set("code_challenge", pkce.Challenge)
	q.Set("code_challenge_method", "S256")
	if len(o.Entry.Scopes) > 0 {
		q.Set("scope", strings.Join(o.Entry.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), pkce, nil
}

// Exchange trades an authorization code for tokens.
func (o *OAuth) Exchange(ctx context.Context, code, verifier string) (Token, error) {
	if !o.Configured() {
		return Token{}, fmt.Errorf("connectors: %s oauth is not configured", o.Entry.Slug)
	}
	return o.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {o.RedirectURL},
		"client_id":     {o.Entry.ClientID},
		"code_verifier": {verifier},
	})
}

// Refresh renews an access token.
func (o *OAuth) Refresh(ctx context.Context, refresh string) (Token, error) {
	if !o.Configured() {
		return Token{}, fmt.Errorf("connectors: %s oauth is not configured", o.Entry.Slug)
	}
	if refresh == "" {
		return Token{}, errors.New("connectors: no refresh token")
	}
	return o.token(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {o.Entry.ClientID},
	})
}

func (o *OAuth) token(ctx context.Context, form url.Values) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Entry.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, fmt.Errorf("connectors: oauth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("connectors: oauth: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Token{}, fmt.Errorf("connectors: oauth read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Token{}, fmt.Errorf("connectors: oauth token HTTP %d", resp.StatusCode)
	}
	var out struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		TokenType        string `json:"token_type"`
		Scope            string `json:"scope"`
		ExpiresIn        int    `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Token{}, fmt.Errorf("connectors: oauth decode: %w", err)
	}
	if out.Error != "" {
		return Token{}, fmt.Errorf("connectors: oauth: %s", out.Error)
	}
	if out.AccessToken == "" {
		return Token{}, errors.New("connectors: oauth returned no access token")
	}
	return Token{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken,
		TokenType: out.TokenType, Scope: out.Scope, ExpiresIn: out.ExpiresIn}, nil
}

// State is one pending OAuth authorization.
type State struct {
	Slug        string
	ChatID      int64
	Verifier    string
	RedirectURL string
	Issued      time.Time
}

// States holds single-use OAuth state tokens for ten minutes.
type States struct {
	mu    sync.Mutex
	items map[string]State
	now   func() time.Time
	max   int
}

// NewStates creates an empty state store.
func NewStates() *States {
	return &States{items: map[string]State{}, now: time.Now, max: 128}
}

// Put stores state and its PKCE verifier, expiring old entries first.
func (s *States) Put(state string, v State) {
	if s == nil || state == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, old := range s.items {
		if now.Sub(old.Issued) > 10*time.Minute {
			delete(s.items, key)
		}
	}
	if len(s.items) >= s.max {
		for key := range s.items {
			delete(s.items, key)
			break
		}
	}
	v.Issued = now
	s.items[state] = v
}

// Take consumes state exactly once. An expired or unknown state is refused.
func (s *States) Take(state string) (State, error) {
	if s == nil || state == "" {
		return State{}, ErrUnknownState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[state]
	delete(s.items, state)
	if !ok || s.now().Sub(v.Issued) > 10*time.Minute {
		return State{}, ErrUnknownState
	}
	return v, nil
}
