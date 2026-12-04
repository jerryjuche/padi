package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jerryjuche/padi/internal/gateway/mcp"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return key
}

// GitHub's hosted MCP accepts a PAT and answers a device-flow user token with
// HTTP 400, so a host-provided token must show up as a normal connector.
func TestStaticTokenServesGitHubWithoutTheVault(t *testing.T) {
	svc := &Service{Registry: DefaultRegistry(), Static: map[string]string{"github": "github_pat_test"}}
	list, err := svc.List(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Slug != "github" || list[0].MCPURL == "" {
		t.Fatalf("list=%+v, want one usable github connector", list)
	}
	c, token, err := svc.AccessToken(context.Background(), 42, "github")
	if err != nil {
		t.Fatal(err)
	}
	if token != "github_pat_test" {
		t.Fatalf("token=%q, want the host token", token)
	}
	if c.DisplayName != "GitHub" {
		t.Fatalf("display=%q, want the registry name", c.DisplayName)
	}
}

// Disconnect has to keep a host-provided connector off. Its token lives in the
// gateway's environment, so removing a vault row alone put GitHub straight back
// on the next /connector and the tap looked ignored.
func TestDisconnectedStaticConnectorStaysOff(t *testing.T) {
	static := map[string]string{"github": "github_pat_test"}
	off := mergeStatic(nil, map[string]bool{"github": true}, static, DefaultRegistry())
	if len(off) != 0 {
		t.Fatalf("list=%+v, want nothing while github is disconnected", off)
	}
	again := mergeStatic(nil, nil, static, DefaultRegistry())
	if len(again) != 1 || again[0].Slug != "github" {
		t.Fatalf("list=%+v, want github back once the connector is re-enabled", again)
	}
}

// A disconnect on an older build blanked mcp_url and display_name for a
// host-token connector; re-enabling only flipped the flag. Without enrichment
// the connector was listed as enabled but skipped for having no endpoint, and
// chat answered "nothing is connected".
func TestEnrichFillsFieldsALostRowDropped(t *testing.T) {
	stored := []Connector{{Slug: "github", AuthType: AuthBearer}}
	list := mergeStatic(stored, nil, map[string]string{"github": "tok"}, DefaultRegistry())
	if len(list) != 1 || list[0].MCPURL != "" {
		t.Fatalf("precondition: the stored row keeps its empty url, got %+v", list)
	}
	got := enrich(list[0], DefaultRegistry())
	if got.MCPURL == "" || got.DisplayName != "GitHub" {
		t.Fatalf("enriched=%+v, want the registry endpoint and name", got)
	}
}

// GitHub's hosted MCP rejects a request that carries the protocol version only
// in the HTTP header, so every outbound call must repeat it in params._meta.
func TestRPCIncludesProtocolMeta(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	defer srv.Close()

	reg := DefaultRegistry()
	if err := reg.Add(Entry{Slug: "github", DisplayName: "GitHub", MCPURL: srv.URL, AuthType: AuthBearer}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Registry: reg, Static: map[string]string{"github": "github_pat_test"}}
	if _, err := svc.ListTools(context.Background(), 1, "github"); err != nil {
		t.Fatal(err)
	}
	params, _ := body["params"].(map[string]any)
	meta, _ := params["_meta"].(map[string]any)
	if got := meta["io.modelcontextprotocol/protocolVersion"]; got != mcp.ProtocolVersion {
		t.Fatalf("protocolVersion=%v, want %s", got, mcp.ProtocolVersion)
	}
}

func TestVaultRoundTripAndTamper(t *testing.T) {
	v, err := NewVault(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := v.Seal([]byte("ghu_secret_token"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "ghu_") {
		t.Fatal("sealed value leaks the plaintext")
	}
	plain, err := v.Open(sealed)
	if err != nil || string(plain) != "ghu_secret_token" {
		t.Fatalf("open = %q, %v", plain, err)
	}
	sealed[len(sealed)-1] ^= 0xff
	if _, err := v.Open(sealed); err == nil {
		t.Fatal("tampered ciphertext must fail authentication")
	}
	if out, err := v.Seal(nil); err != nil || out != nil {
		t.Fatalf("empty seal = %v, %v", out, err)
	}
	if _, err := NewVault([]byte("short")); err == nil {
		t.Fatal("a short key must be refused")
	}
}

func TestParseMasterKey(t *testing.T) {
	key := testKey(t)
	for _, form := range []string{
		base64.StdEncoding.EncodeToString(key),
		base64.RawURLEncoding.EncodeToString(key),
		"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20",
	} {
		got, err := ParseMasterKey(form)
		if err != nil {
			t.Fatalf("%s: %v", form, err)
		}
		if len(got) != 32 {
			t.Fatalf("len = %d", len(got))
		}
	}
	if _, err := ParseMasterKey(""); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("err = %v", err)
	}
	if _, err := ParseMasterKey("not-a-key"); err == nil {
		t.Fatal("garbage key must be refused")
	}
}

func TestPKCEChallenge(t *testing.T) {
	p, err := NewPKCE()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Verifier) < 43 || len(p.Verifier) > 128 {
		t.Fatalf("verifier length = %d", len(p.Verifier))
	}
	sum := sha256.Sum256([]byte(p.Verifier))
	if p.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatal("challenge is not S256(verifier)")
	}
	other, _ := NewPKCE()
	if other.Verifier == p.Verifier {
		t.Fatal("verifiers must be unique")
	}
}

func TestStatesSingleUse(t *testing.T) {
	s := NewStates()
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }
	s.Put("state-1", State{Slug: "github", ChatID: 7, Verifier: "v"})
	got, err := s.Take("state-1")
	if err != nil || got.Slug != "github" || got.ChatID != 7 {
		t.Fatalf("take = %+v, %v", got, err)
	}
	if _, err := s.Take("state-1"); !errors.Is(err, ErrUnknownState) {
		t.Fatalf("second take err = %v", err)
	}
	s.Put("state-2", State{Slug: "canva"})
	now = now.Add(11 * time.Minute)
	if _, err := s.Take("state-2"); !errors.Is(err, ErrUnknownState) {
		t.Fatalf("expired state err = %v", err)
	}
}

func TestRegistryDefaultsAndValidation(t *testing.T) {
	r := DefaultRegistry()
	gh, ok := r.Get("github")
	if !ok || gh.AuthType != AuthDeviceFlow || gh.MCPURL == "" {
		t.Fatalf("github entry = %+v", gh)
	}
	if len(r.List()) < 5 {
		t.Fatalf("registry has %d entries", len(r.List()))
	}
	if err := r.Add(Entry{Slug: "bad slug", MCPURL: "https://x", AuthType: AuthBearer}); err == nil {
		t.Fatal("invalid slug must be refused")
	}
	if err := r.Add(Entry{Slug: "x1", MCPURL: "ftp://x", AuthType: AuthBearer}); err == nil {
		t.Fatal("non-http mcp_url must be refused")
	}
	if err := r.Add(Entry{Slug: "x2", MCPURL: "https://x", AuthType: "magic"}); err == nil {
		t.Fatal("unknown auth type must be refused")
	}
}

func TestGitHubDeviceFlow(t *testing.T) {
	var polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.Form.Get("client_id") != "Iv1.test" {
			t.Errorf("client_id = %q", r.Form.Get("client_id"))
		}
		switch r.URL.Path {
		case "/device":
			_, _ = w.Write([]byte(`{"device_code":"dev","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`))
		case "/token":
			polls++
			switch polls {
			case 1:
				_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			case 2:
				_, _ = w.Write([]byte(`{"error":"slow_down"}`))
			default:
				_, _ = w.Write([]byte(`{"access_token":"ghu_token","refresh_token":"ghr_refresh","token_type":"bearer","scope":"repo","expires_in":28800}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	flow := &DeviceFlow{ClientID: "Iv1.test", DeviceURL: srv.URL + "/device", TokenURL: srv.URL + "/token"}
	code, err := flow.Request(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if code.UserCode != "ABCD-1234" || code.Interval != 5 || code.VerificationURI != GitHubVerifyURL {
		t.Fatalf("code = %+v", code)
	}
	if _, err := flow.Poll(context.Background(), code); !errors.Is(err, ErrPending) {
		t.Fatalf("err = %v, want ErrPending", err)
	}
	if _, err := flow.Poll(context.Background(), code); !errors.Is(err, ErrSlowDown) {
		t.Fatalf("err = %v, want ErrSlowDown", err)
	}
	tok, err := flow.Poll(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "ghu_token" || tok.RefreshToken != "ghr_refresh" || tok.ExpiresIn != 28800 {
		t.Fatalf("token = %+v", tok)
	}
	expiry := tok.ExpiresAt(time.Unix(0, 0))
	if expiry == nil || !expiry.Equal(time.Unix(28800, 0)) {
		t.Fatalf("expiry = %v", expiry)
	}
	if (&DeviceFlow{}).Request(context.Background(), ""); false {
		t.Fatal("unreachable")
	}
	if _, err := (&DeviceFlow{}).Request(context.Background(), ""); err == nil {
		t.Fatal("missing client id must be refused")
	}
}

func TestOAuthAuthURLAndRequirement(t *testing.T) {
	o := &OAuth{RedirectURL: "https://padi.example/oauth/callback"}
	if o.Configured() {
		t.Fatal("a provider without endpoints must not be configured")
	}
	if _, _, err := o.AuthURL("s"); err == nil {
		t.Fatal("AuthURL must refuse an unconfigured provider")
	}
	o.Entry = Entry{Slug: "canva", ClientID: "cid", AuthorizeURL: "https://canva.example/auth", TokenURL: "https://canva.example/token", Scopes: []string{"design:read"}}
	raw, pkce, err := o.AuthURL("state-9")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"code_challenge_method=S256", "state=state-9", "client_id=cid", "scope=design%3Aread"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("auth URL missing %s: %s", want, raw)
		}
	}
	if pkce.Verifier == "" || !strings.Contains(raw, "code_challenge="+pkce.Challenge) {
		t.Fatalf("pkce mismatch: %s", raw)
	}
}

func TestDecodeRPCStream(t *testing.T) {
	stream := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n\n"
	result, err := decodeRPC([]byte(stream), "text/event-stream")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]bool
	if err := json.Unmarshal(result, &out); err != nil || !out["ok"] {
		t.Fatalf("result = %s, %v", result, err)
	}
	if _, err := decodeRPC([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"nope"}}`), "application/json"); err == nil {
		t.Fatal("an upstream error must surface")
	}
	if _, err := decodeRPC([]byte(`{"jsonrpc":"2.0","id":1}`), "application/json"); err == nil {
		t.Fatal("a response without result must fail")
	}
}

func TestFlatten(t *testing.T) {
	res := flatten(json.RawMessage(`{"content":[{"type":"text","text":"one"},{"type":"text","text":"two"}],"isError":true}`))
	if res.Text != "one\ntwo" || !res.IsError {
		t.Fatalf("flatten = %+v", res)
	}
	res = flatten(json.RawMessage(`{"plain":1}`))
	if !strings.Contains(res.Text, `"plain":1`) {
		t.Fatalf("fallback = %q", res.Text)
	}
}
