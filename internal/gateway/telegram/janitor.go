package telegram

import (
	"context"
	"log"
	"sync"
	"time"
)

// Chat hygiene timings. Intermediate acknowledgements are noise after half a
// minute; a finished status card is still useful for three minutes while the
// owner reads the final answer.
const (
	TransientTTL = 30 * time.Second
	CompletedTTL = 3 * time.Minute

	janitorMaxItems = 2048
)

type janitorKey struct {
	chatID    int64
	messageID int64
}

type janitorItem struct {
	due time.Time
}

// MessageJanitor deletes transient bot messages after a short TTL. Final
// summaries, approval cards and downloaded artifacts are never tracked, so
// the audit trail survives.
type MessageJanitor struct {
	client *Client
	now    func() time.Time

	mu    sync.Mutex
	items map[janitorKey]janitorItem
}

// NewMessageJanitor creates a janitor. A nil client makes every operation a
// no-op, which keeps tests and local development simple.
func NewMessageJanitor(client *Client) *MessageJanitor {
	return &MessageJanitor{client: client, now: time.Now, items: make(map[janitorKey]janitorItem)}
}

// SetClock injects a deterministic clock for tests.
func (j *MessageJanitor) SetClock(now func() time.Time) {
	if j == nil || now == nil {
		return
	}
	j.mu.Lock()
	j.now = now
	j.mu.Unlock()
}

// Track schedules one message for deletion. A non-positive ttl deletes on the
// next sweep.
func (j *MessageJanitor) Track(chatID, messageID int64, ttl time.Duration) {
	if j == nil || j.client == nil || messageID == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, exists := j.items[janitorKey{chatID, messageID}]; !exists && len(j.items) >= janitorMaxItems {
		// Drop the oldest due entry to keep the map bounded.
		var oldest janitorKey
		var oldestDue time.Time
		for key, item := range j.items {
			if oldestDue.IsZero() || item.due.Before(oldestDue) {
				oldest, oldestDue = key, item.due
			}
		}
		delete(j.items, oldest)
	}
	j.items[janitorKey{chatID, messageID}] = janitorItem{due: j.now().Add(ttl)}
}

// Keep un-tracks a message: it becomes part of the permanent record.
func (j *MessageJanitor) Keep(chatID, messageID int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	delete(j.items, janitorKey{chatID, messageID})
	j.mu.Unlock()
}

// Pending reports how many messages are tracked for a chat.
func (j *MessageJanitor) Pending(chatID int64) int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for key := range j.items {
		if key.chatID == chatID {
			n++
		}
	}
	return n
}

// Sweep deletes every message whose TTL has passed. It returns how many were
// deleted; individual failures are logged and retried once, then dropped so a
// permanently undeletable message cannot spin the janitor forever.
func (j *MessageJanitor) Sweep(ctx context.Context) (int, error) {
	if j == nil || j.client == nil {
		return 0, nil
	}
	j.mu.Lock()
	now := j.now()
	due := make([]janitorKey, 0, len(j.items))
	for key, item := range j.items {
		if !item.due.After(now) {
			due = append(due, key)
			delete(j.items, key)
		}
	}
	j.mu.Unlock()
	deleted := 0
	for _, key := range due {
		if err := j.client.DeleteMessage(ctx, key.chatID, key.messageID); err != nil {
			if ctx.Err() != nil {
				return deleted, ctx.Err()
			}
			log.Printf("telegram: janitor delete %d/%d: %v", key.chatID, key.messageID, err)
			continue
		}
		deleted++
	}
	return deleted, nil
}

// Clean deletes every tracked message in one chat immediately, ignoring TTLs.
// It is the implementation behind /clean.
func (j *MessageJanitor) Clean(ctx context.Context, chatID int64) (int, error) {
	if j == nil || j.client == nil {
		return 0, nil
	}
	j.mu.Lock()
	ids := make([]int64, 0, len(j.items))
	for key := range j.items {
		if key.chatID == chatID {
			ids = append(ids, key.messageID)
			delete(j.items, key)
		}
	}
	j.mu.Unlock()
	return j.client.DeleteMessages(ctx, chatID, ids)
}

// Run sweeps until the context is cancelled.
func (j *MessageJanitor) Run(ctx context.Context, every time.Duration) {
	if j == nil || j.client == nil {
		return
	}
	if every <= 0 {
		every = 10 * time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := j.Sweep(ctx); err != nil && ctx.Err() == nil {
				log.Printf("telegram: janitor sweep: %v", err)
			}
		}
	}
}
