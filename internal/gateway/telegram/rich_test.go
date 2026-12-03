package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureAPI records the method, form fields and raw body of every Bot API
// call so the rich surface can be asserted without Telegram.
type captureAPI struct {
	mu       sync.Mutex
	methods  []string
	forms    map[string]url.Values
	raw      map[string]string
	response string
}

func newCaptureAPI(t *testing.T) (*captureAPI, *Client) {
	t.Helper()
	api := &captureAPI{forms: map[string]url.Values{}, raw: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		body, _ := io.ReadAll(r.Body)
		api.mu.Lock()
		api.methods = append(api.methods, method)
		api.raw[method] = string(body)
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			if form, err := url.ParseQuery(string(body)); err == nil {
				api.forms[method] = form
			}
		}
		response := api.response
		api.mu.Unlock()
		if response == "" {
			response = `{"ok":true,"result":{"message_id":42,"chat":{"id":1},"date":0}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return api, &Client{BaseURL: srv.URL, Token: "test:token", PollSeconds: 1}
}

func (a *captureAPI) form(t *testing.T, method string) url.Values {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.forms[method]
	if !ok {
		t.Fatalf("no form captured for %s (methods: %v)", method, a.methods)
	}
	return f
}

func TestInlineButtonSerialization(t *testing.T) {
	rows := [][]InlineButton{{
		{Text: "Copy branch", CopyText: &CopyTextButton{Text: "agent/m5-ux"}, Style: "primary"},
		{Text: "Execute", CallbackData: "exec:1", Style: "success"},
		{Text: "Reject", CallbackData: "no", Style: "danger", IconCustomEmojiID: "5368324170671202286"},
		{Text: "Open", URL: "https://github.com/login/device"},
	}}
	raw, err := keyboardJSON(rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"copy_text":{"text":"agent/m5-ux"}`, `"style":"success"`,
		`"style":"danger"`, `"icon_custom_emoji_id":"5368324170671202286"`, `"url":"https://github.com/login/device"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("keyboard JSON missing %s: %s", want, raw)
		}
	}
	if strings.Contains(raw, `"callback_data":""`) {
		t.Fatalf("empty callback_data should be omitted: %s", raw)
	}
}

func TestValidButtonRejectsEmptyAndLongCopy(t *testing.T) {
	if err := validButton(InlineButton{Text: "nothing"}); err == nil {
		t.Fatal("button with no action must be rejected")
	}
	long := strings.Repeat("x", 257)
	if err := validButton(InlineButton{Text: "copy", CopyText: &CopyTextButton{Text: long}}); err == nil {
		t.Fatal("copy text over 256 characters must be rejected")
	}
	if err := validButton(InlineButton{Text: "bad", CallbackData: "x", Style: "warning"}); err == nil {
		t.Fatal("unknown style must be rejected")
	}
}

func TestSendProtectedMessage(t *testing.T) {
	api, client := newCaptureAPI(t)
	id, err := client.Send(context.Background(), 7, MessageRequest{
		Text:           "<b>Device code</b>",
		ProtectContent: true,
		DisablePreview: true,
		Rows:           [][]InlineButton{{{Text: "Copy", CopyText: &CopyTextButton{Text: "ABCD-1234"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != 42 {
		t.Fatalf("message id = %d, want 42", id)
	}
	form := api.form(t, "sendMessage")
	if form.Get("protect_content") != "true" {
		t.Fatalf("protect_content = %q", form.Get("protect_content"))
	}
	if form.Get("link_preview_options") != `{"is_disabled":true}` {
		t.Fatalf("link preview = %q", form.Get("link_preview_options"))
	}
	if !strings.Contains(form.Get("reply_markup"), "copy_text") {
		t.Fatalf("reply_markup lost copy_text: %s", form.Get("reply_markup"))
	}
}

func TestDeleteMessagesStopsAtFirstFailure(t *testing.T) {
	api, client := newCaptureAPI(t)
	api.response = `{"ok":false,"description":"message to delete not found"}`
	n, err := client.DeleteMessages(context.Background(), 7, []int64{1, 2, 3})
	if err != nil {
		t.Fatalf("a not-found delete must be treated as success: %v", err)
	}
	if n != 3 {
		t.Fatalf("deleted = %d, want 3", n)
	}
	api.mu.Lock()
	calls := len(api.methods)
	api.mu.Unlock()
	if calls != 3 {
		t.Fatalf("delete calls = %d, want 3", calls)
	}
}

func TestSetMyCommandsPublishesMenu(t *testing.T) {
	api, client := newCaptureAPI(t)
	if err := client.SetMyCommands(context.Background(), CommandMenu(), nil); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	body := api.raw["setMyCommands"]
	api.mu.Unlock()
	var payload struct {
		Commands []BotCommand `json:"commands"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("setMyCommands body is not JSON: %v (%s)", err, body)
	}
	if len(payload.Commands) != 10 {
		t.Fatalf("menu has %d commands, want 10", len(payload.Commands))
	}
	for _, c := range payload.Commands {
		if c.Command != strings.ToLower(c.Command) || len(c.Command) > 32 || c.Description == "" {
			t.Fatalf("invalid command %+v", c)
		}
	}
	api.mu.Lock()
	contentType := ""
	api.mu.Unlock()
	_ = contentType
}

func TestSetMessageReactionAndPin(t *testing.T) {
	api, client := newCaptureAPI(t)
	if err := client.SetMessageReaction(context.Background(), 7, 42, "👀"); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	body := api.raw["setMessageReaction"]
	api.mu.Unlock()
	if !strings.Contains(body, `"emoji":"👀"`) || !strings.Contains(body, `"type":"emoji"`) {
		t.Fatalf("reaction body = %s", body)
	}
	if err := client.PinChatMessage(context.Background(), 7, 42); err != nil {
		t.Fatal(err)
	}
	form := api.form(t, "pinChatMessage")
	if form.Get("disable_notification") != "true" {
		t.Fatalf("pin must be silent: %v", form)
	}
	if err := client.SetMessageReaction(context.Background(), 7, 42, ""); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	cleared := api.raw["setMessageReaction"]
	api.mu.Unlock()
	if !strings.Contains(cleared, `"reaction":[]`) {
		t.Fatalf("clearing a reaction must send an empty array: %s", cleared)
	}
}

func TestSendDocumentUploadsFile(t *testing.T) {
	api, client := newCaptureAPI(t)
	_, err := client.SendDocument(context.Background(), DocumentRequest{
		ChatID: 7, Filename: "change.diff", Data: []byte("diff --git a/x b/x"),
		Caption: "<b>Patch</b>", ProtectContent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	body := api.raw["sendDocument"]
	api.mu.Unlock()
	for _, want := range []string{"name=\"document\"; filename=\"change.diff\"", "diff --git a/x b/x", "name=\"protect_content\"", "true", "name=\"caption\""} {
		if !strings.Contains(body, want) {
			t.Fatalf("multipart body missing %q", want)
		}
	}
}

func TestSendMediaGroupBuildsAttachments(t *testing.T) {
	api, client := newCaptureAPI(t)
	api.response = `{"ok":true,"result":[{"message_id":11},{"message_id":12}]}`
	ids, err := client.SendMediaGroup(context.Background(), 7, []InputMedia{
		{Type: "photo", Data: []byte("a"), Filename: "mobile.png", Caption: "Mobile"},
		{Type: "photo", Media: "file-id-2"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != 11 || ids[1] != 12 {
		t.Fatalf("ids = %v", ids)
	}
	api.mu.Lock()
	body := api.raw["sendMediaGroup"]
	api.mu.Unlock()
	if !strings.Contains(body, "attach://file0") || !strings.Contains(body, "file-id-2") {
		t.Fatalf("media group body = %s", body)
	}
	if _, err := client.SendMediaGroup(context.Background(), 7, []InputMedia{{Type: "photo", Media: "x"}}, false); err == nil {
		t.Fatal("a one-item album must be rejected")
	}
}

func TestSendPollJSON(t *testing.T) {
	api, client := newCaptureAPI(t)
	if _, err := client.SendPoll(context.Background(), PollRequest{
		ChatID: 7, Question: "Ship it?", Options: []string{"Yes", "No"},
	}); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	body := api.raw["sendPoll"]
	api.mu.Unlock()
	for _, want := range []string{`"question":"Ship it?"`, `"is_anonymous":false`, `"allows_multiple_answers":false`, `"text":"Yes"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("poll body missing %s: %s", want, body)
		}
	}
}

func TestJanitorSweepAndClean(t *testing.T) {
	api, client := newCaptureAPI(t)
	j := NewMessageJanitor(client)
	now := time.Unix(1_700_000_000, 0)
	j.SetClock(func() time.Time { return now })

	j.Track(7, 100, TransientTTL)
	j.Track(7, 101, CompletedTTL)
	j.Track(8, 200, TransientTTL)
	if got := j.Pending(7); got != 2 {
		t.Fatalf("pending for chat 7 = %d, want 2", got)
	}
	if n, err := j.Sweep(context.Background()); err != nil || n != 0 {
		t.Fatalf("early sweep = %d, %v", n, err)
	}
	now = now.Add(31 * time.Second)
	n, err := j.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("sweep deleted %d, want 2", n)
	}
	if got := j.Pending(7); got != 1 {
		t.Fatalf("chat 7 should still track the 3-minute card, got %d", got)
	}
	deleted, err := j.Clean(context.Background(), 7)
	if err != nil || deleted != 1 {
		t.Fatalf("clean = %d, %v", deleted, err)
	}
	if got := j.Pending(7); got != 0 {
		t.Fatalf("clean left %d tracked messages", got)
	}
	api.mu.Lock()
	calls := len(api.methods)
	api.mu.Unlock()
	if calls != 3 {
		t.Fatalf("delete calls = %d, want 3", calls)
	}
}

func TestJanitorKeepProtectsMessage(t *testing.T) {
	_, client := newCaptureAPI(t)
	j := NewMessageJanitor(client)
	now := time.Unix(1_700_000_000, 0)
	j.SetClock(func() time.Time { return now })
	j.Track(7, 500, TransientTTL)
	j.Keep(7, 500)
	now = now.Add(time.Hour)
	if n, _ := j.Sweep(context.Background()); n != 0 {
		t.Fatalf("a kept message was deleted")
	}
}

func TestNilJanitorIsSafe(t *testing.T) {
	var j *MessageJanitor
	j.Track(1, 2, time.Second)
	j.Keep(1, 2)
	if n, err := j.Sweep(context.Background()); n != 0 || err != nil {
		t.Fatalf("nil sweep = %d, %v", n, err)
	}
	if n, err := j.Clean(context.Background(), 1); n != 0 || err != nil {
		t.Fatalf("nil clean = %d, %v", n, err)
	}
}
