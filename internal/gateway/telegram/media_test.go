package telegram

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sizePtr(n int) *int { return &n }

func TestMediaFromUpdatePicksLargestPhoto(t *testing.T) {
	u := Update{Message: &Message{
		MessageID: 7,
		Chat:      Chat{ID: 42, Type: "private"},
		Caption:   "what is this error",
		Photo: []photoSize{
			{FileID: "small", Width: 90, Height: 90},
			{FileID: "large", Width: 1280, Height: 1200, FileSize: sizePtr(180000)},
			{FileID: "medium", Width: 800, Height: 750},
		},
	}}
	m, ok := MediaFromUpdate(u)
	if !ok {
		t.Fatal("photo update was not recognised")
	}
	if m.FileID != "large" {
		t.Fatalf("FileID = %q, want the largest photo", m.FileID)
	}
	if m.Kind != MediaPhoto || !m.IsImage() {
		t.Fatalf("kind = %q, image = %v", m.Kind, m.IsImage())
	}
	if m.Caption != "what is this error" || m.ChatID != 42 || m.MessageID != 7 {
		t.Fatalf("update context lost: %+v", m)
	}
	if m.Size != 180000 {
		t.Fatalf("Size = %d, want 180000", m.Size)
	}
}

func TestMediaFromUpdateDocument(t *testing.T) {
	u := Update{Message: &Message{
		MessageID: 9,
		Chat:      Chat{ID: 1},
		Document: &Document{
			FileID:   "doc1",
			FileName: "Q3 report.pdf",
			MimeType: "application/pdf",
			FileSize: sizePtr(4000),
		},
	}}
	m, ok := MediaFromUpdate(u)
	if !ok || m.Kind != MediaDocument {
		t.Fatalf("document update: ok = %v, kind = %q", ok, m.Kind)
	}
	if m.IsImage() {
		t.Fatal("a PDF must not be treated as an image")
	}
	if got := BaseName(m); got != "Q3_report.pdf" {
		t.Fatalf("BaseName = %q, want Q3_report.pdf", got)
	}
}

func TestMediaFromUpdateIgnoresPlainText(t *testing.T) {
	if _, ok := MediaFromUpdate(Update{Message: &Message{Text: "hello"}}); ok {
		t.Fatal("plain text must not be media")
	}
	if _, ok := MediaFromUpdate(Update{}); ok {
		t.Fatal("an update without a message must not be media")
	}
}

func TestInboxNameRejectsPathTraversal(t *testing.T) {
	// path.Base drops every directory component, so a hostile file_name can
	// only ever produce a file inside the inbox, never above it.
	cases := map[string]string{
		"../../etc/passwd":           "passwd.txt",
		"/abs/path/id_rsa":           "id_rsa.txt",
		"..\\..\\windows\\hosts.txt": "hosts.txt",
		".env":                       "env.txt",
	}
	for raw, want := range cases {
		m := Media{Kind: MediaDocument, FileName: raw, MIME: "text/plain", MessageID: 3}
		if got := BaseName(m); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", raw, got, want)
		}
		if strings.ContainsAny(InboxName(m), "/\\") {
			t.Errorf("InboxName(%q) kept a path separator: %q", raw, InboxName(m))
		}
	}
}

func TestInboxNameAddsExtensionFromMime(t *testing.T) {
	m := Media{Kind: MediaDocument, FileName: "notes", MIME: "application/pdf", MessageID: 5}
	if got := BaseName(m); got != "notes.pdf" {
		t.Fatalf("BaseName = %q, want notes.pdf", got)
	}
	if got := InboxName(m); got != "5-notes.pdf" {
		t.Fatalf("InboxName = %q, want 5-notes.pdf", got)
	}
}

func TestStageMediaWritesOwnerOnlyInboxFile(t *testing.T) {
	dir := t.TempDir()
	m := Media{Kind: MediaDocument, FileName: "scan.pdf", MIME: "application/pdf", MessageID: 11}
	rel, err := StageMedia(dir, m, []byte("pdf bytes"))
	if err != nil {
		t.Fatalf("StageMedia: %v", err)
	}
	if rel != filepath.Join(InboxDir, "11-scan.pdf") {
		t.Fatalf("rel = %q", rel)
	}
	staged, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if string(staged) != "pdf bytes" {
		t.Fatalf("staged content = %q", staged)
	}
	info, err := os.Stat(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestStageMediaRefusesMissingWorkspace(t *testing.T) {
	if _, err := StageMedia("", Media{FileName: "a.txt"}, []byte("x")); err == nil {
		t.Fatal("staging without a workspace must fail")
	}
}

func TestReadTextRejectsBinary(t *testing.T) {
	if _, ok := ReadText([]byte{0xff, 0xfe, 0x00, 0x01}); ok {
		t.Fatal("binary payload was accepted as text")
	}
	text, ok := ReadText([]byte("hello\nworld"))
	if !ok || text != "hello\nworld" {
		t.Fatalf("ReadText = %q, %v", text, ok)
	}
	long := strings.Repeat("a", MaxTextChars+500)
	got, ok := ReadText([]byte(long))
	if !ok || len([]rune(got)) > MaxTextChars+20 {
		t.Fatalf("truncation failed: %d runes", len([]rune(got)))
	}
}

func TestDownloadFetchesFileThroughGetFile(t *testing.T) {
	var servedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{"file_path":"photos/file_1.jpg","file_size":11}}`)
		case strings.HasPrefix(r.URL.Path, "/file/botTOKEN/"):
			servedPath = r.URL.Path
			_, _ = io.WriteString(w, "image-bytes")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	data, path, err := c.Download(context.Background(), "abc", 1024)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if string(data) != "image-bytes" {
		t.Fatalf("data = %q", data)
	}
	if path != "photos/file_1.jpg" {
		t.Fatalf("path = %q", path)
	}
	if servedPath != "/file/botTOKEN/photos/file_1.jpg" {
		t.Fatalf("served path = %q", servedPath)
	}
}

func TestDownloadRefusesOversizedFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"file_path":"docs/big.pdf","file_size":999999}}`)
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	if _, _, err := c.Download(context.Background(), "abc", 1024); err == nil {
		t.Fatal("an oversized file must be refused before it is downloaded")
	}
}
