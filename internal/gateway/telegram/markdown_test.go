package telegram

import (
	"strings"
	"testing"
)

func TestHTMLFromMarkdownRendersHeadingsBulletsAndBold(t *testing.T) {
	in := "**Overview**\n\nThe profile is at **40%**.\n\n### Quick wins\n\n- Add architecture bullets\n* Clarify API design\n"
	want := "<b>Overview</b>\n\nThe profile is at <b>40%</b>.\n\n<b>Quick wins</b>\n\n• Add architecture bullets\n• Clarify API design"
	if got := HTMLFromMarkdown(in); got != want {
		t.Fatalf("HTMLFromMarkdown()=\n%q\nwant\n%q", got, want)
	}
}

func TestHTMLFromMarkdownEscapesModelText(t *testing.T) {
	got := HTMLFromMarkdown("Use <script>alert(1)</script> & **be <careful>**")
	want := "Use &lt;script&gt;alert(1)&lt;/script&gt; &amp; <b>be &lt;careful&gt;</b>"
	if got != want {
		t.Fatalf("HTMLFromMarkdown()=%q want %q", got, want)
	}
}

func TestHTMLFromMarkdownLeavesCodeShapeAlone(t *testing.T) {
	// Underscores in file names and globs are text, not emphasis.
	in := "Edit `pkg/__init__.py` and check *.go files"
	if got := HTMLFromMarkdown(in); got != "Edit <code>pkg/__init__.py</code> and check *.go files" {
		t.Fatalf("HTMLFromMarkdown()=%q", got)
	}
}

func TestHTMLFromMarkdownCollapsesBlankRuns(t *testing.T) {
	got := HTMLFromMarkdown("one\n\n\n\ntwo")
	if got != "one\n\ntwo" {
		t.Fatalf("HTMLFromMarkdown()=%q", got)
	}
	if got := HTMLFromMarkdown("   \n\n"); got != "" {
		t.Fatalf("whitespace-only answer became %q", got)
	}
}

func TestSplitKeepsChunksUnderTheLimit(t *testing.T) {
	long := strings.Repeat("a line of the answer\n", 400)
	chunks := Split(long, 3000)
	if len(chunks) < 2 {
		t.Fatalf("Split() returned %d chunks for %d runes", len(chunks), len([]rune(long)))
	}
	for i, c := range chunks {
		if len([]rune(c)) > 3000 {
			t.Fatalf("chunk %d has %d runes", i, len([]rune(c)))
		}
	}
}
