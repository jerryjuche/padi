// Package telegram implements the M1 long-polling bot and event renderer.
package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ContextKey is the type for context keys used to pass data such as *Client.
type contextKey struct {
	name string
}

// ClientKey is the context key used to pass *Client to handlers such as HandlePhoto.
var ClientKey = contextKey{name: "telegram.client"}

// Client is a small Telegram Bot API client. BaseURL is overridable so the
// whole loop can be tested locally with httptest.
type Client struct {
	BaseURL     string
	Token       string
	HTTP        *http.Client
	PollSeconds int
}

// Update is the subset of a Telegram update used by the gateway.
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
	PollAnswer    *PollAnswer    `json:"poll_answer"`
}

// PollAnswer is one owner vote. Only the poll ID, the voter and the chosen
// option indexes are used; poll questions are never parsed as commands.
type PollAnswer struct {
	PollID    string `json:"poll_id"`
	User      User   `json:"user"`
	OptionIDs []int  `json:"option_ids"`
}

// Message is the subset of a Telegram message used by the gateway. A media
// upload carries Caption instead of Text, and Photo or Document instead of
// neither: the poller routes those to handleMedia before the text path.
type Message struct {
	MessageID int64       `json:"message_id"`
	Chat      Chat        `json:"chat"`
	From      User        `json:"from"`
	Text      string      `json:"text"`
	Caption   string      `json:"caption"`
	Photo     []photoSize `json:"photo"`
	Document  *Document   `json:"document"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type User struct {
	ID int64 `json:"id"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

// InlineButton is one Telegram inline-keyboard button. Exactly one action is
// set: CallbackData (a callback_query), URL, CopyText (instant clipboard) or
// WebApp. Style tints the button on clients that support it.
type InlineButton struct {
	Text              string          `json:"text"`
	CallbackData      string          `json:"callback_data,omitempty"`
	URL               string          `json:"url,omitempty"`
	CopyText          *CopyTextButton `json:"copy_text,omitempty"`
	Style             string          `json:"style,omitempty"`
	IconCustomEmojiID string          `json:"icon_custom_emoji_id,omitempty"`
	WebApp            *WebAppInfo     `json:"web_app,omitempty"`
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: time.Duration(c.PollSeconds+10) * time.Second}
}

// redactedError hides the bot token that net/http embeds in transport errors
// while keeping the original error unwrap-able for errors.Is.
type redactedError struct {
	err   error
	token string
}

func (e *redactedError) Error() string {
	if e.token == "" {
		return e.err.Error()
	}
	return strings.ReplaceAll(e.err.Error(), e.token, "<redacted>")
}

func (e *redactedError) Unwrap() error { return e.err }

func (c *Client) redact(err error) error {
	return &redactedError{err: err, token: c.Token}
}

func (c *Client) call(ctx context.Context, method string, params url.Values, out any) error {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	endpoint := base + "/bot" + c.Token + "/" + method
	var req *http.Request
	var err error
	if len(params) > 0 {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(params.Encode()))
		if err != nil {
			return c.redact(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("telegram: %s: %w", method, c.redact(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if method == "editMessageText" && isMessageNotModified(body) {
			return nil
		}
		return fmt.Errorf("telegram: %s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("telegram: decode %s: %w", method, err)
	}
	if !envelope.OK {
		return fmt.Errorf("telegram: %s: %s", method, envelope.Description)
	}
	if out == nil || len(envelope.Result) == 0 {
		return nil
	}
	return json.Unmarshal(envelope.Result, out)
}

// GetUpdates long-polls from the given offset (first update ID to return).
func (c *Client) GetUpdates(ctx context.Context, offset int64) ([]Update, error) {
	params := url.Values{}
	params.Set("offset", strconv.FormatInt(offset, 10))
	params.Set("timeout", strconv.Itoa(c.PollSeconds))
	params.Set("allowed_updates", `["message","callback_query","poll_answer"]`)
	var updates []Update
	if err := c.call(ctx, "getUpdates", params, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

// Download fetches one Telegram file into memory. getFile is capped at 20 MB by
// Telegram itself; maxBytes keeps an oversized upload from exhausting the
// gateway's memory. The returned file path is Telegram's own, which is useless
// to a caller except for logging.
func (c *Client) Download(ctx context.Context, fileID string, maxBytes int64) (data []byte, filePath string, err error) {
	if strings.TrimSpace(fileID) == "" {
		return nil, "", fmt.Errorf("telegram: download: empty file id")
	}
	var file struct {
		FilePath string `json:"file_path"`
		FileSize int64  `json:"file_size"`
	}
	if err := c.call(ctx, "getFile", url.Values{"file_id": {fileID}}, &file); err != nil {
		return nil, "", fmt.Errorf("telegram: getFile: %w", err)
	}
	if file.FilePath == "" {
		return nil, "", fmt.Errorf("telegram: getFile returned no file_path")
	}
	if maxBytes > 0 && file.FileSize > maxBytes {
		return nil, file.FilePath, fmt.Errorf("telegram: file is %d bytes, limit is %d", file.FileSize, maxBytes)
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/file/bot"+c.Token+"/"+file.FilePath, nil)
	if err != nil {
		return nil, file.FilePath, c.redact(err)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, file.FilePath, fmt.Errorf("telegram: download: %w", c.redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, file.FilePath, fmt.Errorf("telegram: download: HTTP %d", resp.StatusCode)
	}
	limit := maxBytes
	if limit <= 0 {
		limit = 20 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, file.FilePath, fmt.Errorf("telegram: read download: %w", c.redact(err))
	}
	if int64(len(body)) > limit {
		return nil, file.FilePath, fmt.Errorf("telegram: file exceeds %d bytes", limit)
	}
	return body, file.FilePath, nil
}

// SendMessage sends an HTML message and returns its message ID.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) (int64, error) {
	return c.SendMessageKeyboard(ctx, chatID, text, nil)
}

// SendMessageKeyboard sends an HTML message with an optional inline keyboard.
// Each inner slice is one row of buttons.
func (c *Client) SendMessageKeyboard(ctx context.Context, chatID int64, text string, rows [][]InlineButton) (int64, error) {
	params := url.Values{}
	params.Set("chat_id", strconv.FormatInt(chatID, 10))
	params.Set("text", text)
	params.Set("parse_mode", "HTML")
	if markup, err := keyboardJSON(rows); err != nil {
		return 0, err
	} else if markup != "" {
		params.Set("reply_markup", markup)
	}
	var msg Message
	if err := c.call(ctx, "sendMessage", params, &msg); err != nil {
		return 0, err
	}
	return msg.MessageID, nil
}

// isMessageNotModified recognises Telegram's benign no-op edit response. It
// happens when a streamed status is identical to the final text/keyboard, and
// must not turn an otherwise successful task into a failure.
func isMessageNotModified(body []byte) bool {
	var envelope struct {
		Description string `json:"description"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return false
	}
	return strings.Contains(envelope.Description, "message is not modified")
}

func keyboardJSON(rows [][]InlineButton) (string, error) {
	if len(rows) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(map[string]any{"inline_keyboard": rows})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// EditMessageText updates a message in place; used for streamed tokens.
func (c *Client) EditMessageText(ctx context.Context, chatID, messageID int64, text string) error {
	return c.EditMessageTextKeyboard(ctx, chatID, messageID, text, nil)
}

// EditMessageTextKeyboard updates a message and its optional inline keyboard.
func (c *Client) EditMessageTextKeyboard(ctx context.Context, chatID, messageID int64, text string, rows [][]InlineButton) error {
	params := url.Values{}
	params.Set("chat_id", strconv.FormatInt(chatID, 10))
	params.Set("message_id", strconv.FormatInt(messageID, 10))
	params.Set("text", text)
	params.Set("parse_mode", "HTML")
	if markup, err := keyboardJSON(rows); err != nil {
		return err
	} else if markup != "" {
		params.Set("reply_markup", markup)
	}
	return c.call(ctx, "editMessageText", params, nil)
}

// AnswerCallbackQuery acknowledges an inline button press.
func (c *Client) AnswerCallbackQuery(ctx context.Context, id, text string) error {
	params := url.Values{}
	params.Set("callback_query_id", id)
	if text != "" {
		params.Set("text", text)
	}
	return c.call(ctx, "answerCallbackQuery", params, nil)
}
