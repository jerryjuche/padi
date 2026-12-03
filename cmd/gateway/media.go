package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jerryjuche/padi/internal/gateway/telegram"
)

// visionPrompt is the standing brief for every image answer. A screenshot is
// read for what the owner needs to decide or do, not for a tour of the
// interface: the takeaway comes first, exact text is quoted, chrome is left out.
const visionPrompt = `You are reading this image for its owner, who wants the point of it, not a tour of the interface.

Answer in this order:
1. Two sentences at most: the takeaway — what the screen, photo or chart is telling them, the number that matters, or the problem that is visible.
2. "What it says" — only when there is text worth quoting: copy headings, scores, thresholds, list items, button and field labels, code and error text exactly as written, as short bullets. Never restate a figure, label or error from memory.
3. "What I'd do" — at most three concrete next steps, and only ones the image actually supports.

Rules: quote what is exact and paraphrase nothing that is exact. Leave out menus, icons, avatars, breadcrumbs, theme toggles and other chrome. If something is drawn on the image (an arrow, a circle, a highlight), say what it points at. If text is too small or clipped to read, say so instead of guessing. Stay under 200 words unless the owner asks for more.`

// visionRequest is the instruction sent with an image: the standing brief plus
// the owner's own words. A caption used to replace the brief entirely, so
// "analyze this" reached the model with no guidance and produced a page tour.
func visionRequest(caption string) string {
	caption = strings.TrimSpace(caption)
	if caption == "" {
		return visionPrompt
	}
	return visionPrompt + "\n\nThe owner sent this image with the message: " + caption +
		"\nAnswer that request, and keep the structure above unless it asks for something else."
}

// textPrompt is the default question for a readable document with no caption.
const textPrompt = "Summarise this document for the owner: what it is, the key points, and anything that needs action."

// mediaLimit is the configured per-upload ceiling in bytes.
func (a *application) mediaLimit() int64 {
	mb := a.cfg.Telegram.PhotoMaxMB
	if mb <= 0 {
		mb = telegram.MaxMediaBytes >> 20
	}
	return int64(mb) << 20
}

// handleMedia is the single entry point for photos and documents. It downloads
// the file, stages it inside the chat's workspace when one is open, and then
// answers by the fastest route that can actually read it: the vision alias for
// images, the router for plain text, and the workspace agent for formats that
// need pdftotext or a Python extractor.
func (a *application) handleMedia(ctx context.Context, u telegram.Update) error {
	m, ok := telegram.MediaFromUpdate(u)
	if !ok {
		return nil
	}
	if m.ChatID == 0 {
		return nil
	}
	name := telegram.BaseName(m)
	key := fmt.Sprintf("media-%d-%d", m.ChatID, m.MessageID)

	data, _, err := a.tg.Download(ctx, m.FileID, a.mediaLimit())
	if err != nil {
		// Reported to the owner, then the cursor advances: a file Telegram no
		// longer serves must not be retried every two seconds forever.
		log.Printf("gateway: media download %s: %v", name, scrubForUser(err))
		_, sendErr := a.tg.SendMessage(ctx, m.ChatID,
			"I couldn't download "+name+". Telegram only serves a file while it still holds it, and this bot accepts up to "+
				fmt.Sprintf("%d MB", a.mediaLimit()>>20)+". Send it again or send a smaller copy.")
		if sendErr != nil {
			log.Printf("gateway: media download notice: %v", scrubForUser(sendErr))
		}
		return &telegram.ReportedError{Err: err}
	}

	staged := ""
	if chat := a.getChat(m.ChatID); chat != nil {
		if dir := chat.workspaceDir(); dir != "" {
			rel, stageErr := telegram.StageMedia(dir, m, data)
			if stageErr != nil {
				log.Printf("gateway: stage %s: %v", name, scrubForUser(stageErr))
			} else {
				staged = rel
			}
		}
	}

	if m.IsImage() {
		return a.answerImage(ctx, m, name, data, staged)
	}
	return a.answerDocument(ctx, m, name, data, staged, key)
}

// answerImage sends the picture to the vision alias and keeps the exchange in
// chat memory, so "what about the top left?" refers to the same image.
func (a *application) answerImage(ctx context.Context, m telegram.Media, name string, data []byte, staged string) error {
	if a.chatClient == nil {
		return a.reply(ctx, m.ChatID, "I can't read images right now: the model router is not configured.")
	}
	prompt := visionRequest(m.Caption)
	answer, err := a.chatClient.DescribeImage(ctx, a.cfg.OpenCodeAlias("vision"), prompt, m.MIME, data)
	if err != nil {
		log.Printf("gateway: vision %s: %v", name, scrubForUser(err))
		hint := ""
		if staged != "" {
			hint = " It is saved as " + staged + " in the workspace, so I can still work with it there."
		}
		_, sendErr := a.tg.SendMessage(ctx, m.ChatID, "I couldn't read that image: the vision route is unavailable."+hint)
		if sendErr != nil {
			log.Printf("gateway: vision notice: %v", scrubForUser(sendErr))
		}
		return &telegram.ReportedError{Err: err}
	}

	state := a.getDirect(m.ChatID)
	caption := strings.TrimSpace(m.Caption)
	if caption == "" {
		caption = "(no caption)"
	}
	state.add("user", "[image "+name+"] "+caption)
	state.add("assistant", answer)

	reply := answer
	if staged != "" {
		reply += "\n\nSaved to " + staged + " in the workspace."
	}
	return a.replyMarkdown(ctx, m.ChatID, reply, a.buttonsForChat(m.ChatID))
}

// answerDocument answers readable text directly. Formats that need an
// extractor are staged and handed to the workspace agent, because the gateway
// image is distroless and ships no PDF or Office tooling.
func (a *application) answerDocument(ctx context.Context, m telegram.Media, name string, data []byte, staged, key string) error {
	if telegram.TextLike(name) {
		text, ok := telegram.ReadText(data)
		if ok && a.chatClient != nil {
			prompt := strings.TrimSpace(m.Caption)
			if prompt == "" {
				prompt = textPrompt
			}
			answer, err := a.chatClient.Complete(ctx, a.buildDirectSystem(ctx, m.ChatID, ""), nil,
				prompt+"\n\n--- document: "+name+" ---\n"+text)
			if err != nil {
				log.Printf("gateway: document chat %s: %v", name, scrubForUser(err))
				return a.reply(ctx, m.ChatID, "I couldn't read that document: the chat model is unavailable right now.")
			}
			state := a.getDirect(m.ChatID)
			state.add("user", "[document "+name+"] "+strings.TrimSpace(m.Caption))
			state.add("assistant", answer)
			reply := answer
			if staged != "" {
				reply += "\n\nSaved to " + staged + " in the workspace."
			}
			// Same markdown-in-plain-text problem as a photo answer.
			return a.replyMarkdown(ctx, m.ChatID, reply, a.buttonsForChat(m.ChatID))
		}
	}

	if staged == "" {
		return a.reply(ctx, m.ChatID, "I can open "+name+" only inside a workspace, because that is where the PDF and Office tools live. "+
			"Send clone <owner/repo> first and I'll stage it there, or send the first page as a photo and I'll read it with vision.")
	}

	chat := a.getChat(m.ChatID)
	if chat == nil {
		return a.reply(ctx, m.ChatID, "That workspace closed before I could read "+name+". Send the file again after reopening a repository.")
	}
	repo, _, _, _, _ := chat.detail()
	if err := a.enqueueTask(ctx, m.ChatID, command{
		repo:     repo,
		prompt:   telegram.DocumentPrompt(staged, m.Caption),
		readOnly: true,
	}, key, false); err != nil {
		return err
	}
	return nil
}
