package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jerryjuche/padi/internal/gateway/telegram"
)

func TestVisionRequestKeepsTheBriefWhenACaptionArrives(t *testing.T) {
	if got := visionRequest("   "); got != visionPrompt {
		t.Fatalf("captionless request=%q, want the standing brief", got)
	}
	got := visionRequest("analize this pic")
	if !strings.Contains(got, visionPrompt) {
		t.Fatal("a caption must not replace the brief")
	}
	if !strings.Contains(got, "analize this pic") {
		t.Fatalf("caption lost: %q", got)
	}
}

func TestVisionPromptAsksForTheTakeawayFirst(t *testing.T) {
	// The failure this prevents: a reply that tours the interface (breadcrumbs,
	// theme toggle, bell) and buries the score the owner actually cares about.
	for _, want := range []string{"takeaway", "exactly", "chrome", "under 200 words"} {
		if !strings.Contains(visionPrompt, want) {
			t.Fatalf("visionPrompt is missing %q", want)
		}
	}
	if strings.Contains(visionPrompt, "2-4 short sentences") {
		t.Fatal("the old describe-it caption is back")
	}
}

func TestPhotoAnswerIsSentAsRenderedTelegramHTML(t *testing.T) {
	var mu sync.Mutex
	var texts []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		texts = append(texts, r.Form.Get("text"))
		mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
	}))
	defer tg.Close()
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"**Profile review**\n\nThe score is **40%** against a **60%** pass mark.\n\n- Add architecture bullets\n- Clarify API design"},"finish_reason":"stop"}]}`)
	}))
	defer router.Close()

	a := &application{
		cfg: defaults(),
		tg:  &telegram.Client{BaseURL: tg.URL, Token: "test", HTTP: tg.Client()},
		chatClient: &routerChatClient{
			BaseURL: router.URL, Token: "router-secret", Model: "padi/agent-chat", HTTP: router.Client(),
		},
		pending: make(map[int64]string),
		modes:   make(map[int64]string),
		chats:   make(map[int64]*chatSession),
		direct:  make(map[int64]*directChatState),
	}
	err := a.answerImage(context.Background(), telegram.Media{
		ChatID: 42, FileID: "file-1", Kind: telegram.MediaPhoto, MIME: "image/jpeg", Caption: "analyze this",
	}, "photo.jpg", []byte("jpeg-bytes"), "")
	if err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(texts) != 1 {
		t.Fatalf("sent %d messages, want 1: %q", len(texts), texts)
	}
	got := texts[0]
	for _, want := range []string{"<b>Profile review</b>", "<b>40%</b>", "• Add architecture bullets", "• Clarify API design"} {
		if !strings.Contains(got, want) {
			t.Fatalf("reply is missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "**") || strings.Contains(got, "- Add") {
		t.Fatalf("markdown leaked into the reply: %q", got)
	}
}
