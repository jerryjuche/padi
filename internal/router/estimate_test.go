package router

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEstimateTokensPricesAnImageFlat(t *testing.T) {
	// 240 KB of base64 is ~320k "text tokens" under the four-chars rule, which
	// is more than the vision provider's 120k context: a photo must not be
	// measured that way or the max_context filter drops the only vision target.
	huge := "data:image/jpeg;base64," + strings.Repeat("A", 240<<10)
	body, err := json.Marshal(map[string]any{
		"model": "padi/agent-vision",
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": strings.Repeat("x", 400)},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": huge}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}

	got := estimateTokens(body, envelope.Messages, true)
	if got < imageTokens || got > imageTokens+200 {
		t.Fatalf("estimateTokens()=%d, want roughly %d for one text part and one image", got, imageTokens+100)
	}
	if raw := len(body) / 4; got >= raw/10 {
		t.Fatalf("estimateTokens()=%d still follows the %d-token raw body size", got, raw)
	}
}

func TestEstimateTokensKeepsTextRule(t *testing.T) {
	body := []byte(`{"model":"padi/agent-chat","messages":[{"role":"user","content":"hello"}]}`)
	var envelope struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if got, want := estimateTokens(body, envelope.Messages, false), len(body)/4; got != want {
		t.Fatalf("estimateTokens()=%d want %d", got, want)
	}
}
