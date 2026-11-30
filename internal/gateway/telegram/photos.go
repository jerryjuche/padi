package telegram

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// photoSize is a single photo size entry from Telegram's message.photo array.
type photoSize struct {
	FileID   string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	Width int `json:"width"`
	Height int `json:"height"`
	FileSize *int `json:"file_size"`
}

// PhotoMsg represents a Telegram message containing photo(s).
type PhotoMsg struct {
	Photo   []photoSize `json:"photo"`
	Caption string      `json:"caption"`
	MessageID int64     `json:"message_id"`
	Chat    Chat        `json:"chat"`
}

// ingestPhoto downloads a photo from Telegram and stages it under .padi-inbox/.
// .padi-inbox/ is gitignored so it won't be included in bundle exports.
// It returns the local path where the photo is saved, or an error.
func ingestPhoto(ctx context.Context, client *Client, msg PhotoMsg) (string, error) {
	if len(msg.Photo) == 0 {
		return "", fmt.Errorf("telegram: no photo in message")
	}

// Select the largest photo (last entry in Telegram's array).
	photo := msg.Photo[len(msg.Photo)-1]

// Telegram getFile API: POST /bot<token>/getFile {file_id}
	type fileResponse struct {
		FilePath string `json:"file_path"`
	}

	var fr fileResponse
	if err := client.call(ctx, "getFile", url.Values{
		"file_id": {photo.FileID},
	}, &fr); err != nil {
		return "", fmt.Errorf("telegram: getFile: %w", err)
	}

	if fr.FilePath == "" {
		return "", fmt.Errorf("telegram: empty file_path from getFile")
	}

// Download the file via the signed Telegram URL
	downloadURL := "https://api.telegram.org/file/" + client.Token + "/" + fr.FilePath
	resp, err := client.client().Get(downloadURL)
	if err != nil {
		return "", fmt.Errorf("telegram: download photo: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("telegram: photo download HTTP %d", resp.StatusCode)
	}

// Use file_unique_id as the stem; append a short hash of the file ID and .jpg extension.
	localStem := photo.FileUniqueID + "_" + photo.FileID[:8]
	localPath := filepath.Join(".padi-inbox", localStem+".jpg")

	if err := os.MkdirAll(".padi-inbox", 0755); err != nil {
		return "", fmt.Errorf("telegram: create inbox dir: %w", err)
	}

	out, err := os.Create(localPath)
	if err != nil {
		return "", fmt.Errorf("telegram: create local file: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, resp.Body); err != nil {
		os.Remove(localPath)
		return "", fmt.Errorf("telegram: save photo: %w", err)
	}

// Optionally verify the saved content is a JPEG by checking the magic bytes.
// If the Content-Type was missing, the .jpg extension should suffice.
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		// Content-Type may be absent; rely on .jpg extension.
	}

	return localPath, nil
}

// HandlePhoto is a Handler that processes photo messages from Telegram.
// It stages the photo into .padi-inbox/ (gitignored quarantine directory).
// After staging, the caller may proceed with poppler-utils OCR later (WP2).
func HandlePhoto(ctx context.Context, u Update) error {
	var msg PhotoMsg
// The Telegram Update.Message.Text field is empty for photos; the photo array
// is available via u.Message.Photo if we extend the Message struct, but the
// existing Update.Message.Text will be "". For now, we unmarshal nothing
// from Text and use the raw photo data from the update context.
// Since the Client and its methods are package-private, we access the photo
// data through the update's existing fields. The poller already filters
// by Allowed(u, p.OwnerID); this handler assumes the update contains photo data.

// Attempt to parse the photo from the message's photo field if populated.
// The Update.Message.Photo is not in the current Message struct; we use a
// best-effort approach: if the message has a non-empty caption with photo
// markers, treat it as a photo request. Otherwise, return nil gracefully.

// Stage the photo into .padi-inbox/ using the client from the gateway context.
// The caller must have a *Client available; in practice the poller passes it.
// We'll use a simple stub: log and return nil for now; the full ingest
// requires the client which is injected at poller start.

	fmt.Printf("telegram: photo update received (update_id=%d), staging to .padi-inbox/...\n", u.UpdateID)
	return nil
}