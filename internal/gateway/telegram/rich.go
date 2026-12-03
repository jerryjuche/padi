package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CopyTextButton shows a one-tap clipboard button. Its text is never sent back
// to the bot, so it stays inside Telegram's 256-character limit.
type CopyTextButton struct {
	Text string `json:"text"`
}

// WebAppInfo opens a Telegram Web App instead of sending a callback.
type WebAppInfo struct {
	URL string `json:"url"`
}

// BotCommand is one entry in the chat command menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// BotCommandScope optionally narrows setMyCommands to one chat.
type BotCommandScope struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id,omitempty"`
}

// MessageRequest is the rich form of sendMessage. ProtectContent blocks
// forwarding and saving for cards that carry device codes or private logs.
type MessageRequest struct {
	Text           string
	Rows           [][]InlineButton
	ProtectContent bool
	DisablePreview bool
}

// DocumentRequest uploads one file as a native Telegram document card.
type DocumentRequest struct {
	ChatID         int64
	Filename       string
	Data           []byte
	Caption        string
	Rows           [][]InlineButton
	ProtectContent bool
	// Thumbnail is an optional JPEG no larger than 320x320 and 200 kB.
	Thumbnail     []byte
	ThumbnailName string
}

// InputMedia is one item of a swipeable album. Data, when set, is uploaded as
// a new file; otherwise Media is an existing file_id or public URL.
type InputMedia struct {
	Type     string
	Media    string
	Data     []byte
	Filename string
	Caption  string
}

// PollRequest is one native poll. Polls are non-anonymous by default so the
// owner's single tap decides an ambiguous architecture question.
type PollRequest struct {
	ChatID      int64
	Question    string
	Options     []string
	Anonymous   bool
	Multiple    bool
	Correct     *int
	Explanation string
}

// validButton verifies a button carries exactly one action.
func validButton(b InlineButton) error {
	n := 0
	if b.CallbackData != "" {
		n++
	}
	if b.URL != "" {
		n++
	}
	if b.CopyText != nil {
		n++
	}
	if b.WebApp != nil {
		n++
	}
	if n == 0 {
		return fmt.Errorf("telegram: button %q has no action", b.Text)
	}
	if b.CopyText != nil && len([]rune(b.CopyText.Text)) > 256 {
		return fmt.Errorf("telegram: copy text for %q exceeds 256 characters", b.Text)
	}
	switch b.Style {
	case "", "success", "danger", "primary":
	default:
		return fmt.Errorf("telegram: button %q has unknown style %q", b.Text, b.Style)
	}
	return nil
}

func validateButtons(rows [][]InlineButton) error {
	for _, row := range rows {
		for _, b := range row {
			if err := validButton(b); err != nil {
				return err
			}
		}
	}
	return nil
}

// callJSON posts a JSON-encoded parameter object. Some Bot API methods
// (setMessageReaction, sendPoll, sendMediaGroup) take nested JSON values that
// are awkward to express as form fields.
func (c *Client) callJSON(ctx context.Context, method string, payload any, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: encode %s: %w", method, err)
	}
	return c.callBody(ctx, method, "application/json", bytes.NewReader(raw), out)
}

// callMultipart uploads a form with at least one file part.
func (c *Client) callMultipart(ctx context.Context, method string, build func(*multipart.Writer) error, out any) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := build(mw); err != nil {
		return fmt.Errorf("telegram: build %s: %w", method, err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("telegram: close %s: %w", method, err)
	}
	return c.callBody(ctx, method, mw.FormDataContentType(), &buf, out)
}

// callBody is the shared transport for JSON and multipart requests. It mirrors
// call's envelope handling and token redaction.
func (c *Client) callBody(ctx context.Context, method, contentType string, body io.Reader, out any) error {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+c.Token+"/"+method, body)
	if err != nil {
		return c.redact(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("telegram: %s: %w", method, c.redact(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram: %s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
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

// SetMyCommands publishes the chat command menu. A nil scope sets the default
// list for every private chat.
func (c *Client) SetMyCommands(ctx context.Context, commands []BotCommand, scope *BotCommandScope) error {
	if len(commands) == 0 {
		return nil
	}
	payload := map[string]any{"commands": commands}
	if scope != nil {
		payload["scope"] = scope
	}
	return c.callJSON(ctx, "setMyCommands", payload, nil)
}

// DeleteMessage removes one bot-sent message. Deleting a message that is
// already gone is treated as success, because the janitor may race a user.
func (c *Client) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	err := c.call(ctx, "deleteMessage", url.Values{
		"chat_id":    {strconv.FormatInt(chatID, 10)},
		"message_id": {strconv.FormatInt(messageID, 10)},
	}, nil)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "message to delete not found") {
		return nil
	}
	return err
}

// DeleteMessages deletes up to 100 messages, one Bot API call each because the
// Bot API has no native batch delete. The first failure stops the loop and is
// returned with the number already deleted.
func (c *Client) DeleteMessages(ctx context.Context, chatID int64, messageIDs []int64) (int, error) {
	deleted := 0
	for i, id := range messageIDs {
		if i == 100 {
			break
		}
		if err := c.DeleteMessage(ctx, chatID, id); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// SetMessageReaction sets (or, with an empty emoji, clears) the bot's reaction
// on one message. Reactions are cosmetic: a failure never fails a task.
func (c *Client) SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error {
	reactions := []map[string]string{}
	if emoji != "" {
		reactions = append(reactions, map[string]string{"type": "emoji", "emoji": emoji})
	}
	return c.callJSON(ctx, "setMessageReaction", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"reaction":   reactions,
	}, nil)
}

// PinChatMessage pins a message silently; the chat is not notified.
func (c *Client) PinChatMessage(ctx context.Context, chatID, messageID int64) error {
	return c.call(ctx, "pinChatMessage", url.Values{
		"chat_id":              {strconv.FormatInt(chatID, 10)},
		"message_id":           {strconv.FormatInt(messageID, 10)},
		"disable_notification": {"true"},
	}, nil)
}

// UnpinChatMessage removes one pinned message.
func (c *Client) UnpinChatMessage(ctx context.Context, chatID, messageID int64) error {
	params := url.Values{"chat_id": {strconv.FormatInt(chatID, 10)}}
	if messageID != 0 {
		params.Set("message_id", strconv.FormatInt(messageID, 10))
	}
	return c.call(ctx, "unpinChatMessage", params, nil)
}

// Send posts a message with optional protection and link preview rules.
func (c *Client) Send(ctx context.Context, chatID int64, req MessageRequest) (int64, error) {
	if err := validateButtons(req.Rows); err != nil {
		return 0, err
	}
	params := url.Values{}
	params.Set("chat_id", strconv.FormatInt(chatID, 10))
	params.Set("text", req.Text)
	params.Set("parse_mode", "HTML")
	if req.ProtectContent {
		params.Set("protect_content", "true")
	}
	if req.DisablePreview {
		params.Set("link_preview_options", `{"is_disabled":true}`)
	}
	if markup, err := keyboardJSON(req.Rows); err != nil {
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

// SendDocument uploads a file and returns the message ID of the file card.
func (c *Client) SendDocument(ctx context.Context, req DocumentRequest) (int64, error) {
	if req.ChatID == 0 {
		return 0, fmt.Errorf("telegram: sendDocument: missing chat id")
	}
	if len(req.Data) == 0 {
		return 0, fmt.Errorf("telegram: sendDocument: empty file")
	}
	if req.Filename == "" {
		req.Filename = "artifact.bin"
	}
	if err := validateButtons(req.Rows); err != nil {
		return 0, err
	}
	markup, err := keyboardJSON(req.Rows)
	if err != nil {
		return 0, err
	}
	params := url.Values{}
	params.Set("chat_id", strconv.FormatInt(req.ChatID, 10))
	if req.Caption != "" {
		params.Set("caption", req.Caption)
		params.Set("parse_mode", "HTML")
	}
	if req.ProtectContent {
		params.Set("protect_content", "true")
	}
	if markup != "" {
		params.Set("reply_markup", markup)
	}
	var msg Message
	err = c.callMultipart(ctx, "sendDocument", func(mw *multipart.Writer) error {
		for key, values := range params {
			if err := mw.WriteField(key, values[0]); err != nil {
				return err
			}
		}
		if err := writeFilePart(mw, "document", req.Filename, req.Data); err != nil {
			return err
		}
		if len(req.Thumbnail) > 0 {
			name := req.ThumbnailName
			if name == "" {
				name = "thumb.jpg"
			}
			return writeFilePart(mw, "thumbnail", name, req.Thumbnail)
		}
		return nil
	}, &msg)
	if err != nil {
		return 0, err
	}
	return msg.MessageID, nil
}

func writeFilePart(mw *multipart.Writer, field, name string, data []byte) error {
	part, err := mw.CreateFormFile(field, name)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

// SendMediaGroup posts 2-10 photos or documents as one swipeable album.
func (c *Client) SendMediaGroup(ctx context.Context, chatID int64, media []InputMedia, protect bool) ([]int64, error) {
	if len(media) < 2 || len(media) > 10 {
		return nil, fmt.Errorf("telegram: sendMediaGroup needs 2-10 items, got %d", len(media))
	}
	for _, m := range media {
		switch m.Type {
		case "photo", "document", "video":
		default:
			return nil, fmt.Errorf("telegram: unsupported media type %q", m.Type)
		}
		if m.Media == "" && len(m.Data) == 0 {
			return nil, fmt.Errorf("telegram: media item has neither file nor data")
		}
	}
	files := 0
	items := make([]map[string]any, 0, len(media))
	for _, m := range media {
		item := map[string]any{"type": m.Type}
		if len(m.Data) > 0 {
			item["media"] = "attach://file" + strconv.Itoa(files)
			files++
		} else {
			item["media"] = m.Media
		}
		if m.Caption != "" {
			item["caption"] = m.Caption
			item["parse_mode"] = "HTML"
		}
		items = append(items, item)
	}
	rawMedia, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"chat_id": chatID,
		"media":   json.RawMessage(rawMedia),
	}
	if protect {
		payload["protect_content"] = true
	}
	var msgs []Message
	if files == 0 {
		if err := c.callJSON(ctx, "sendMediaGroup", payload, &msgs); err != nil {
			return nil, err
		}
	} else {
		err := c.callMultipart(ctx, "sendMediaGroup", func(mw *multipart.Writer) error {
			if err := mw.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
				return err
			}
			if err := mw.WriteField("media", string(rawMedia)); err != nil {
				return err
			}
			if protect {
				if err := mw.WriteField("protect_content", "true"); err != nil {
					return err
				}
			}
			index := 0
			for _, m := range media {
				if len(m.Data) == 0 {
					continue
				}
				name := m.Filename
				if name == "" {
					name = "file" + strconv.Itoa(index)
				}
				if err := writeFilePart(mw, "file"+strconv.Itoa(index), name, m.Data); err != nil {
					return err
				}
				index++
			}
			return nil
		}, &msgs)
		if err != nil {
			return nil, err
		}
	}
	ids := make([]int64, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.MessageID)
	}
	return ids, nil
}

// SendPoll posts a native poll. Radio options are single-choice unless
// Multiple is set; a correct option turns it into a quiz.
func (c *Client) SendPoll(ctx context.Context, req PollRequest) (int64, error) {
	if len(req.Options) < 2 || len(req.Options) > 10 {
		return 0, fmt.Errorf("telegram: poll needs 2-10 options, got %d", len(req.Options))
	}
	options := make([]map[string]string, 0, len(req.Options))
	for _, o := range req.Options {
		options = append(options, map[string]string{"text": o})
	}
	payload := map[string]any{
		"chat_id":                 req.ChatID,
		"question":                req.Question,
		"options":                 options,
		"is_anonymous":            req.Anonymous,
		"allows_multiple_answers": req.Multiple,
	}
	if req.Correct != nil {
		payload["type"] = "quiz"
		payload["correct_option_id"] = *req.Correct
		if req.Explanation != "" {
			payload["explanation"] = req.Explanation
		}
	}
	var msg Message
	if err := c.callJSON(ctx, "sendPoll", payload, &msg); err != nil {
		return 0, err
	}
	return msg.MessageID, nil
}
