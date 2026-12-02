package telegram

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// InboxDir is where uploads are staged inside a task workspace. CONTRACT.md
// Rule 3 allows exactly one read-write mount, so the inbox lives inside the
// checkout and is excluded from diffs and bundles by name.
const InboxDir = ".padi-inbox"

// MaxMediaBytes is the default per-upload ceiling. Telegram's getFile endpoint
// serves files only up to 20 MB; 10 MB keeps a phone upload quick and well
// inside that limit. config/gateway.yaml telegram.photo_max_mb overrides it.
const MaxMediaBytes = 10 << 20

// MaxTextChars caps how much decoded text reaches a model in one turn.
const MaxTextChars = 12000

// photoSize is one entry of Telegram's message.photo array.
type photoSize struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     *int   `json:"file_size"`
}

// Document is a Telegram file attachment (PDF, Word, CSV, zip, ...).
type Document struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileSize     *int   `json:"file_size"`
}

// MediaKind separates the two pipelines: images go to the vision alias,
// documents are answered as text or staged for the workspace agent.
type MediaKind string

const (
	MediaPhoto    MediaKind = "photo"
	MediaDocument MediaKind = "document"
)

// Media is one upload decoded from a Telegram update.
type Media struct {
	Kind      MediaKind
	FileID    string
	FileName  string
	MIME      string
	Size      int
	Caption   string
	ChatID    int64
	MessageID int64
}

// MediaFromUpdate reports whether this update carries a photo or a document
// and decodes it. Telegram sends the same picture in several sizes, so the
// largest one is chosen for reading text inside it.
func MediaFromUpdate(u Update) (Media, bool) {
	if u.Message == nil {
		return Media{}, false
	}
	m := Media{
		Caption:   strings.TrimSpace(u.Message.Caption),
		ChatID:    u.Message.Chat.ID,
		MessageID: u.Message.MessageID,
	}
	if doc := u.Message.Document; doc != nil {
		m.Kind = MediaDocument
		m.FileID = doc.FileID
		m.FileName = doc.FileName
		m.MIME = strings.ToLower(strings.TrimSpace(doc.MimeType))
		if doc.FileSize != nil {
			m.Size = *doc.FileSize
		}
		return m, m.FileID != ""
	}
	if len(u.Message.Photo) > 0 {
		largest := u.Message.Photo[0]
		for _, p := range u.Message.Photo[1:] {
			if p.Width*p.Height > largest.Width*largest.Height {
				largest = p
			}
		}
		m.Kind = MediaPhoto
		m.FileID = largest.FileID
		m.FileName = "photo.jpg"
		m.MIME = "image/jpeg"
		if largest.FileSize != nil {
			m.Size = *largest.FileSize
		}
		return m, m.FileID != ""
	}
	return Media{}, false
}

// IsImage reports whether this upload should go to the vision alias. A picture
// sent "as a file" keeps its image mime type and is handled the same way.
func (m Media) IsImage() bool {
	return m.Kind == MediaPhoto || strings.HasPrefix(m.MIME, "image/")
}

// BaseName is the owner-facing file name. Every character outside a small
// allowlist is replaced, so a hostile file_name cannot escape the inbox or
// overwrite a tracked file.
func BaseName(m Media) string {
	raw := strings.ReplaceAll(m.FileName, "\\", "/")
	raw = path.Base(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "._-")
	if len(clean) > 60 {
		clean = clean[:60]
	}
	if clean == "" {
		clean = "upload"
	}
	if filepath.Ext(clean) == "" {
		clean += extensionFor(m)
	}
	return clean
}

// InboxName prefixes the message id so two uploads with the same name cannot
// overwrite each other inside one workspace.
func InboxName(m Media) string {
	return strconv.FormatInt(m.MessageID, 10) + "-" + BaseName(m)
}

func extensionFor(m Media) string {
	if m.IsImage() {
		switch m.MIME {
		case "image/png":
			return ".png"
		case "image/webp":
			return ".webp"
		case "image/gif":
			return ".gif"
		default:
			return ".jpg"
		}
	}
	switch m.MIME {
	case "application/pdf":
		return ".pdf"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx"
	case "text/plain", "text/markdown", "text/csv":
		return ".txt"
	}
	return ".bin"
}

// StageMedia writes the upload into <workspace>/.padi-inbox/ with owner-only
// permissions and returns the workspace-relative path the agent should read.
func StageMedia(workspaceDir string, m Media, data []byte) (string, error) {
	if strings.TrimSpace(workspaceDir) == "" {
		return "", fmt.Errorf("telegram: no workspace to stage into")
	}
	dir := filepath.Join(workspaceDir, InboxDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("telegram: create inbox: %w", err)
	}
	name := InboxName(m)
	full := filepath.Join(dir, name)
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("telegram: stage %s: %w", name, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", fmt.Errorf("telegram: write %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("telegram: close %s: %w", name, err)
	}
	return path.Join(InboxDir, name), nil
}

// TextLike reports extensions whose bytes are already readable text, so the
// gateway can answer a document without starting a workspace.
func TextLike(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".json", ".yaml", ".yml",
		".toml", ".ini", ".log", ".go", ".py", ".js", ".ts", ".sh", ".sql",
		".html", ".css", ".xml", ".rs", ".java", ".c", ".h", ".rb", ".php",
		".kt", ".swift", ".env":
		return true
	}
	return false
}

// ReadText returns up to MaxTextChars of decoded text and reports whether the
// payload really was text. A NUL byte or invalid UTF-8 means binary, which the
// gateway must not paste into a prompt.
func ReadText(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	head := data
	if len(head) > 4096 {
		head = head[:4096]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return "", false
	}
	text := strings.TrimSpace(string(data))
	if !utf8.ValidString(text) {
		return "", false
	}
	runes := []rune(text)
	if len(runes) > MaxTextChars {
		text = string(runes[:MaxTextChars]) + "\n…(truncated)"
	}
	return text, text != ""
}

// DocumentPrompt tells the workspace agent how to read a staged file with the
// tools the session image already ships: poppler-utils, python3 and unzip.
func DocumentPrompt(relPath, caption string) string {
	var b strings.Builder
	b.WriteString("The owner uploaded " + relPath + " into this workspace. Read it with tools that are already installed: pdftotext -layout for PDF, python3 with zipfile for .docx/.xlsx/.pptx XML, cat for plain text. Then answer the owner in 2-4 short sentences.")
	if c := strings.TrimSpace(caption); c != "" {
		b.WriteString(" Their message with the file was: " + c)
	} else {
		b.WriteString(" Summarise what it is, the key points, and anything that needs action.")
	}
	b.WriteString(" Do not modify the upload and do not add it to git; " + InboxDir + "/ is a staging area.")
	return b.String()
}
