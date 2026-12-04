package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jerryjuche/padi/internal/gateway/telegram"
)

// fakeTools stands in for the connector service: it advertises one read and one
// write, and records what the gateway actually executed.
type fakeTools struct {
	defs []toolDef

	mu    sync.Mutex
	calls []string
	args  []string
}

func (f *fakeTools) Tools(context.Context, int64) ([]toolDef, []string, []string) {
	return f.defs, []string{"GitHub"}, nil
}

func (f *fakeTools) Call(_ context.Context, _ int64, name string, args json.RawMessage) toolOutcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.args = append(f.args, string(args))
	return toolOutcome{Text: "package main\n\nfunc main() {}\n"}
}

func (f *fakeTools) executed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// newToolChatApp wires a router that asks for one tool call and then answers.
func newToolChatApp(t *testing.T, toolName string, tools *fakeTools) (*application, func() []string, func() int, func()) {
	t.Helper()
	var mu sync.Mutex
	var texts []string
	var sawTools int
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatCompletionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if len(req.Tools) > 0 {
			sawTools++
		}
		mu.Unlock()
		for _, m := range req.Messages {
			if m.Role == "tool" {
				// The second round: the gateway has run the tool, so answer.
				fmt.Fprint(w, `{"choices":[{"message":{"content":"jerryjuche/padi is a Go service with a Telegram gateway."}}]}`)
				return
			}
		}
		payload := fmt.Sprintf(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":%q,"arguments":"{\"owner\":\"jerryjuche\",\"repo\":\"padi\"}"}}]}}]}`, toolName)
		fmt.Fprint(w, payload)
	}))
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		texts = append(texts, r.Form.Get("text"))
		mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	a := &application{
		cfg: defaults(),
		tg:  &telegram.Client{BaseURL: tg.URL, Token: "test", HTTP: tg.Client()},
		chatClient: &routerChatClient{
			BaseURL: router.URL, Token: "router-secret", Model: "padi/agent-chat", HTTP: router.Client(),
		},
		tools:   tools,
		pending: make(map[int64]string),
		modes:   make(map[int64]string),
		chats:   make(map[int64]*chatSession),
		direct:  make(map[int64]*directChatState),
	}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), texts...)
	}
	toolCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return sawTools
	}
	return a, snapshot, toolCount, func() {
		router.Close()
		tg.Close()
	}
}

// A prompt with no active repo and a connected GitHub connector must run the
// tool loop. Before this fix the model was told it had no tools and answered
// "I cannot read repos directly".
func TestDirectChatUsesConnectorToolsWithoutARepo(t *testing.T) {
	tools := &fakeTools{defs: []toolDef{
		{Name: "get_file_contents", Description: "read a file", Schema: json.RawMessage(`{"type":"object"}`)},
		{Name: "create_issue", Description: "open an issue", Schema: json.RawMessage(`{"type":"object"}`), Mutating: true},
	}}
	a, texts, toolCount, closeServers := newToolChatApp(t, "get_file_contents", tools)
	defer closeServers()

	u := telegram.Update{Message: &telegram.Message{
		Chat: telegram.Chat{ID: 42, Type: "private"}, Text: "Can you read repos? Look at jerryjuche/padi",
	}}
	if err := a.handleUpdate(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if a.getChat(42) != nil {
		t.Fatal("a read-only question must not open a container")
	}
	if got := tools.executed(); len(got) != 1 || got[0] != "get_file_contents" {
		t.Fatalf("tools executed=%v, want the read tool once", got)
	}
	out := texts()
	if len(out) != 1 {
		t.Fatalf("replies=%q", out)
	}
	if strings.Contains(out[0], "cannot read repos") || strings.Contains(out[0], "clone owner/repo") {
		t.Fatalf("reply fell back to the repo gate: %q", out[0])
	}
	if !strings.Contains(out[0], "jerryjuche/padi") {
		t.Fatalf("reply=%q", out[0])
	}
	if toolCount() == 0 {
		t.Fatal("the request never advertised tools to the router")
	}
}

// A write in a repo-free chat is refused before it reaches the vendor, and the
// model is told why so it can offer a workspace.
func TestDirectChatRefusesConnectorWritesWithoutARepo(t *testing.T) {
	tools := &fakeTools{defs: []toolDef{
		{Name: "create_issue", Description: "open an issue", Schema: json.RawMessage(`{"type":"object"}`), Mutating: true},
	}}
	var mu sync.Mutex
	var toolOutput string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatCompletionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if m.Role == "tool" {
				mu.Lock()
				toolOutput = m.Content
				mu.Unlock()
				fmt.Fprint(w, `{"choices":[{"message":{"content":"That needs a workspace. Want me to clone jerryjuche/padi?"}}]}`)
				return
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":"create_issue","arguments":"{}"}}]}}]}`)
	}))
	defer router.Close()
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer tg.Close()
	a := &application{
		cfg: defaults(),
		tg:  &telegram.Client{BaseURL: tg.URL, Token: "test", HTTP: tg.Client()},
		chatClient: &routerChatClient{
			BaseURL: router.URL, Token: "router-secret", Model: "padi/agent-chat", HTTP: router.Client(),
		},
		tools:   tools,
		pending: make(map[int64]string),
		modes:   make(map[int64]string),
		chats:   make(map[int64]*chatSession),
		direct:  make(map[int64]*directChatState),
	}
	u := telegram.Update{Message: &telegram.Message{
		Chat: telegram.Chat{ID: 42, Type: "private"}, Text: "Open an issue about the login bug",
	}}
	if err := a.handleUpdate(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if got := tools.executed(); len(got) != 0 {
		t.Fatalf("a write reached the vendor without a workspace: %v", got)
	}
	if !strings.Contains(toolOutput, "Refused") {
		t.Fatalf("tool result=%q, want an explicit refusal", toolOutput)
	}
}

// A connector that is connected but whose token was rejected must never be
// described to the model as "nothing is connected"; that copy sent the owner
// to /connector looking for a connector they already had.
func TestDirectToolsBriefSeparatesBrokenFromMissing(t *testing.T) {
	broken := directToolsBrief(nil, []string{"GitHub"}, []string{"GitHub"}, false)
	if strings.Contains(broken, "Nothing is connected") {
		t.Fatalf("brief=%q claims nothing is connected while GitHub is in the vault", broken)
	}
	if !strings.Contains(broken, "reconnect") {
		t.Fatalf("brief=%q, want a reconnect hint", broken)
	}
	empty := directToolsBrief(nil, nil, nil, false)
	if !strings.Contains(empty, "Nothing is connected") {
		t.Fatalf("brief=%q, want the genuinely-empty message", empty)
	}
	// A disabled vault is a different fault: naming it stops the owner from
	// hunting for a connector that /connector could never have added.
	off := directToolsBrief(nil, nil, nil, true)
	if !strings.Contains(off, "PADI_CONNECTOR_MASTER_KEY") || strings.Contains(off, "Nothing is connected") {
		t.Fatalf("brief=%q, want the disabled-vault cause named", off)
	}
}

func TestRepoTargetInOffersCloneForNamedRepos(t *testing.T) {
	cases := []struct{ text, want string }{
		{"fix the login bug in jerryjuche/padi", "jerryjuche/padi"},
		{"clone https://github.com/jerryjuche/padi and add tests", "jerryjuche/padi"},
		{"Can you read repos?", ""},
		{"how does this project work?", ""},
	}
	for _, tc := range cases {
		if got := repoTargetIn(tc.text); got != tc.want {
			t.Fatalf("repoTargetIn(%q)=%q want %q", tc.text, got, tc.want)
		}
	}
}
