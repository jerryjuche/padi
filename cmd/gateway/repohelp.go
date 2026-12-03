package main

import (
	"regexp"
	"strings"

	"github.com/jerryjuche/padi/internal/gateway/telegram"
)

// repoRefPattern finds owner/repo in ordinary prose. It is only used to offer a
// button, so a false positive costs one unused tap, never an action.
var repoRefPattern = regexp.MustCompile(`(?i)\b([a-z0-9][a-z0-9-]{0,38})/([a-z0-9._-]{1,100})\b`)

// repoHosts are the left halves a URL leaves behind. Without them
// "github.com/jerryjuche" would be read as a repository named com/jerryjuche.
var repoHosts = map[string]bool{
	"com": true, "org": true, "net": true, "io": true, "dev": true,
	"co": true, "app": true, "ai": true, "github": true,
}

// repoTargetIn returns the repository a message names, or "". The gate keeps a
// model alias like padi/agent-chat from being offered as a clone target: the
// message has to look like it is talking about a repo.
func repoTargetIn(text string) string {
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "github.com/") && !strings.Contains(lower, " repo") &&
		!strings.Contains(lower, "/padi") && !strings.HasPrefix(lower, "repo ") {
		return ""
	}
	scan := strings.NewReplacer(
		"https://github.com/", "", "http://github.com/", "", "github.com/", "",
	).Replace(lower)
	for _, match := range repoRefPattern.FindAllString(scan, -1) {
		owner := match[:strings.IndexByte(match, '/')]
		if repoHosts[owner] || strings.Contains(owner, ".") {
			continue
		}
		repo := normalizeRepo(match)
		if !validRepo(repo) {
			continue
		}
		if strings.HasPrefix(repo, "padi/agent") || strings.HasPrefix(repo, "api/") {
			continue
		}
		return repo
	}
	return ""
}

// withCloneButton puts a one-tap clone offer above the standard keyboard, so a
// write request with a known repo does not dead-end in "send me a link".
func (a *application) withCloneButton(chatID int64, rows [][]telegram.InlineButton, repo, prompt string) [][]telegram.InlineButton {
	if repo == "" {
		return rows
	}
	token := a.issueTap(buttonTap{
		ChatID: chatID, Action: "cloneRepo", Kind: repo,
		Prompt: strings.TrimSpace(prompt), Label: repo,
	})
	out := [][]telegram.InlineButton{{{Text: "🌿 Clone & open " + repo, CallbackData: token}}}
	return append(out, rows...)
}
