package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jerryjuche/padi/internal/gateway/research"
	"github.com/jerryjuche/padi/internal/gateway/telegram"
)

// replyRecorder captures the text of gateway replies without Telegram.
type replyRecorder struct {
	mu    sync.Mutex
	texts []string
}

func newTestApp(t *testing.T) (*application, *replyRecorder) {
	t.Helper()
	rec := &replyRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		rec.mu.Lock()
		rec.texts = append(rec.texts, r.Form.Get("text"))
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":7},"date":0}}`))
	}))
	t.Cleanup(srv.Close)
	return &application{
		tg:      &telegram.Client{BaseURL: srv.URL, Token: "test:token", PollSeconds: 1},
		chats:   map[int64]*chatSession{},
		pending: map[int64]string{},
		modes:   map[int64]string{},
		lastMsg: map[int64]int64{},
	}, rec
}

func (r *replyRecorder) last(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.texts) == 0 {
		t.Fatal("no reply was sent")
	}
	return r.texts[len(r.texts)-1]
}

func TestIsM5Command(t *testing.T) {
	yes := []string{"/research what is MCP", "/clean", "/cancel", "/connector", "/connector@padibot connect github", "/preview", "/diff"}
	for _, text := range yes {
		if !isM5Command(text) {
			t.Fatalf("%q should be an M5 command", text)
		}
	}
	no := []string{"", "/status", "/plan build it", "research this", "/cleaner"}
	for _, text := range no {
		if isM5Command(text) {
			t.Fatalf("%q should not be an M5 command", text)
		}
	}
}

func TestResearchPromptFramesEverySource(t *testing.T) {
	prompt := researchPrompt("what changed", []research.Page{
		{URL: "https://a.example", FinalURL: "https://a.example/final", Text: "alpha"},
		{URL: "https://b.example", FinalURL: "https://b.example", Text: "beta"},
	})
	for _, want := range []string{
		`<untrusted_web_content index="1" url="https://a.example/final">`,
		`<untrusted_web_content index="2" url="https://b.example">`,
		"alpha", "beta", "Question: what changed",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestChatForTaskResolvesOnlyItsOwner(t *testing.T) {
	app := &application{chats: map[int64]*chatSession{
		7: {lastTask: taskRecord{ID: "task-a"}},
		8: {lastTask: taskRecord{ID: "task-b"}},
		9: {},
	}}
	if id, ok := app.chatForTask("task-b"); !ok || id != 8 {
		t.Fatalf("task-b -> %d/%t, want 8/true", id, ok)
	}
	if _, ok := app.chatForTask("task-unknown"); ok {
		t.Fatal("an unknown task must not resolve")
	}
	if _, ok := app.chatForTask(""); ok {
		t.Fatal("an empty task must not resolve")
	}
}

func TestMCPGateRefusesUnknownSession(t *testing.T) {
	app := &application{chats: map[int64]*chatSession{}}
	if err := app.mcpGate(context.Background(), "task-x", "github", "create_issue", nil); err == nil {
		t.Fatal("an unknown task must not reach the approval gate")
	}
}

func TestCleanCommandWithoutJanitor(t *testing.T) {
	app, rec := newTestApp(t)
	if err := app.handleM5Command(context.Background(), 7, "/clean"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.last(t), "not available") {
		t.Fatalf("reply = %q", rec.last(t))
	}
}

func TestPreviewAndDiffAreHonest(t *testing.T) {
	app, rec := newTestApp(t)
	if err := app.handleM5Command(context.Background(), 7, "/preview"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.last(t), "No live preview") {
		t.Fatalf("preview reply = %q", rec.last(t))
	}
	if err := app.handleM5Command(context.Background(), 7, "/diff"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.last(t), "publish card") {
		t.Fatalf("diff reply = %q", rec.last(t))
	}
}

func TestResearchWithoutConfiguration(t *testing.T) {
	app, rec := newTestApp(t)
	if err := app.handleM5Command(context.Background(), 7, "/research anything"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.last(t), "not configured") {
		t.Fatalf("reply = %q", rec.last(t))
	}
}

func TestConnectorCommandWithoutVault(t *testing.T) {
	app, rec := newTestApp(t)
	app.m5 = &m5Runtime{cfg: Config{}}
	if err := app.handleM5Command(context.Background(), 7, "/connector"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.last(t), "Connectors are disabled") {
		t.Fatalf("reply = %q", rec.last(t))
	}
}

func TestRandomTokenIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		token := randomToken()
		if len(token) != 32 {
			t.Fatalf("token length = %d", len(token))
		}
		if seen[token] {
			t.Fatal("randomToken repeated")
		}
		seen[token] = true
	}
}

func TestReactWithoutInboundMessageIsSilent(t *testing.T) {
	app, _ := newTestApp(t)
	app.react(context.Background(), 7, "👀")
	app.rememberInbound(7, 0)
	if app.lastMsg[7] != 0 {
		t.Fatal("a zero message id must not be remembered")
	}
}
