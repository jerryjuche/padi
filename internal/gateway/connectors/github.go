package connectors

import (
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

// GitHub's device-flow endpoints. They only need the public GitHub App
// client_id: no client secret, no private key and no PAT on the VM.
const (
	GitHubDeviceURL  = "https://github.com/login/device/code"
	GitHubTokenURL   = "https://github.com/login/oauth/access_token"
	GitHubVerifyURL  = "https://github.com/login/device"
	GitHubGrantType  = "urn:ietf:params:oauth:grant-type:device_code"
	GitHubScopeValue = "repo read:user"
)

// Token is one OAuth token response in the fields the vault stores.
type Token struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	Scope        string
	ExpiresIn    int
}

// ExpiresAt converts ExpiresIn into an absolute deadline. A zero ExpiresIn
// means the token does not expire.
func (t Token) ExpiresAt(now time.Time) *time.Time {
	if t.ExpiresIn <= 0 {
		return nil
	}
	expiry := now.Add(time.Duration(t.ExpiresIn) * time.Second)
	return &expiry
}

// DeviceCode is one pending device authorization.
type DeviceCode struct {
	DeviceCode      string
	UserCode        string
	VerificationURI string
	ExpiresIn       int
	Interval        int
}

// Expires reports whether the user code is stale.
func (d DeviceCode) Expires(now time.Time, issued time.Time) bool {
	if d.ExpiresIn <= 0 {
		return false
	}
	return now.After(issued.Add(time.Duration(d.ExpiresIn) * time.Second))
}

// DeviceFlow performs the GitHub App user-to-server device flow.
type DeviceFlow struct {
	ClientID  string
	DeviceURL string
	TokenURL  string
	HTTP      *http.Client
}

func (d *DeviceFlow) client() *http.Client {
	if d != nil && d.HTTP != nil {
		return d.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (d *DeviceFlow) deviceURL() string {
	if d.DeviceURL != "" {
		return d.DeviceURL
	}
	return GitHubDeviceURL
}

func (d *DeviceFlow) tokenURL() string {
	if d.TokenURL != "" {
		return d.TokenURL
	}
	return GitHubTokenURL
}

func (d *DeviceFlow) post(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("connectors: device request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := d.client().Do(req)
	if err != nil {
		return fmt.Errorf("connectors: device flow: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("connectors: device read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("connectors: device flow HTTP %d: %s", resp.StatusCode, briefError(raw))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("connectors: device decode: %w", err)
	}
	return nil
}

// briefError extracts GitHub's own error fields so a rejected request explains
// itself in the log. Tokens are never in these fields; the text is truncated so
// an HTML error page cannot flood the log.
func briefError(raw []byte) string {
	var body struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(raw, &body) == nil && (body.Error != "" || body.ErrorDescription != "") {
		text := body.Error
		if body.ErrorDescription != "" {
			if text != "" {
				text += ": "
			}
			text += body.ErrorDescription
		}
		return truncateText(text, 200)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "empty response"
	}
	return truncateText(text, 200)
}

func truncateText(value string, n int) string {
	if len(value) <= n {
		return value
	}
	return value[:n] + "…"
}

// Request asks GitHub for a user code.
func (d *DeviceFlow) Request(ctx context.Context, scope string) (DeviceCode, error) {
	if d == nil || strings.TrimSpace(d.ClientID) == "" {
		return DeviceCode{}, errors.New("connectors: GitHub client_id is not configured")
	}
	if scope == "" {
		scope = GitHubScopeValue
	}
	form := url.Values{"client_id": {d.ClientID}, "scope": {scope}}
	var out struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
		Error           string `json:"error"`
	}
	if err := d.post(ctx, d.deviceURL(), form, &out); err != nil {
		return DeviceCode{}, err
	}
	if out.Error != "" {
		return DeviceCode{}, fmt.Errorf("connectors: device code rejected: %s", out.Error)
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return DeviceCode{}, errors.New("connectors: device code response was incomplete")
	}
	interval := out.Interval
	if interval <= 0 {
		interval = 5
	}
	uri := out.VerificationURI
	if uri == "" {
		uri = GitHubVerifyURL
	}
	return DeviceCode{
		DeviceCode: out.DeviceCode, UserCode: out.UserCode,
		VerificationURI: uri, ExpiresIn: out.ExpiresIn, Interval: interval,
	}, nil
}

// Poll exchanges a device code for a token. It returns ErrPending while the
// owner has not finished in the browser, and ErrSlowDown when GitHub asks for
// a longer interval.
func (d *DeviceFlow) Poll(ctx context.Context, code DeviceCode) (Token, error) {
	if d == nil || d.ClientID == "" {
		return Token{}, errors.New("connectors: GitHub client_id is not configured")
	}
	form := url.Values{
		"client_id":   {d.ClientID},
		"device_code": {code.DeviceCode},
		"grant_type":  {GitHubGrantType},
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
	if err := d.post(ctx, d.tokenURL(), form, &out); err != nil {
		return Token{}, err
	}
	switch out.Error {
	case "":
	case "authorization_pending":
		return Token{}, ErrPending
	case "slow_down":
		return Token{}, ErrSlowDown
	case "expired_token":
		return Token{}, ErrCodeExpired
	case "access_denied":
		return Token{}, ErrAccessDenied
	default:
		return Token{}, fmt.Errorf("connectors: device poll: %s", out.Error)
	}
	if out.AccessToken == "" {
		return Token{}, errors.New("connectors: device poll returned no token")
	}
	return Token{
		AccessToken: out.AccessToken, RefreshToken: out.RefreshToken,
		TokenType: out.TokenType, Scope: out.Scope, ExpiresIn: out.ExpiresIn,
	}, nil
}

// Refresh exchanges a 6-month refresh token for a new 8-hour access token.
func (d *DeviceFlow) Refresh(ctx context.Context, refresh string) (Token, error) {
	if d == nil || d.ClientID == "" {
		return Token{}, errors.New("connectors: GitHub client_id is not configured")
	}
	if strings.TrimSpace(refresh) == "" {
		return Token{}, errors.New("connectors: no refresh token")
	}
	form := url.Values{
		"client_id":     {d.ClientID},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
	}
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
	}
	if err := d.post(ctx, d.tokenURL(), form, &out); err != nil {
		return Token{}, err
	}
	if out.Error != "" {
		return Token{}, fmt.Errorf("connectors: refresh: %s", out.Error)
	}
	if out.AccessToken == "" {
		return Token{}, errors.New("connectors: refresh returned no token")
	}
	if out.RefreshToken == "" {
		out.RefreshToken = refresh
	}
	return Token{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken,
		TokenType: out.TokenType, Scope: out.Scope, ExpiresIn: out.ExpiresIn}, nil
}
