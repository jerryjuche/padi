package telegram

import (
	"regexp"
	"strings"
)

// Answers from a model arrive as markdown, but Telegram is sent with
// parse_mode=HTML: markdown left alone reaches the owner as literal asterisks
// and reads like an unfinished draft. HTMLFromMarkdown escapes the model's text
// first (its words are data, not markup) and then applies the small subset a
// chat answer actually uses — bold, inline code, headings and bullets.
//
// Italics and __bold__ are deliberately not converted: "__init__.py" and "*.go"
// are ordinary text in a screenshot of code, and turning them into markup would
// corrupt exactly the strings the owner asked to have quoted.
var (
	headingRe = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.+?)\s*#*\s*$`)
	bulletRe  = regexp.MustCompile(`^\s*[-*•]\s+(.+)$`)
	codeRe    = regexp.MustCompile("`([^`\n]+)`")
	boldRe    = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
)

// markdownEscaper only escapes what Telegram's HTML parser needs, so an
// apostrophe or a plus sign stays readable instead of becoming an entity.
var markdownEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// HTMLFromMarkdown renders one message's worth of markdown as Telegram HTML.
func HTMLFromMarkdown(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blanks := 0
	for _, line := range lines {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			out = append(out, "<b>"+inlineMarkdown(m[1])+"</b>")
			blanks = 0
			continue
		}
		if m := bulletRe.FindStringSubmatch(line); m != nil {
			out = append(out, "• "+inlineMarkdown(m[1]))
			blanks = 0
			continue
		}
		if strings.TrimSpace(line) == "" {
			blanks++
			if blanks > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blanks = 0
		out = append(out, inlineMarkdown(line))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func inlineMarkdown(raw string) string {
	s := markdownEscaper.Replace(raw)
	s = codeRe.ReplaceAllString(s, "<code>$1</code>")
	return boldRe.ReplaceAllString(s, "<b>$1</b>")
}
