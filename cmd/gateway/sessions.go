package main

import (
	"errors"
	"log"
	"strconv"
	"sync"
)

// ErrSessionLimit is returned when every session slot belongs to a chat that is
// still running work. CONTRACT.md Rule 7 keeps the whole gateway to one session
// container so two runs can never exhaust the 2 OCPU / 12 GB VM.
var ErrSessionLimit = errors.New("gateway: one session container at a time")

// sessionLimiter is a counting semaphore keyed by chat. The slot count is the
// global max_sessions value, so it covers every DM, topic and repo in the
// process rather than one chat at a time.
type sessionLimiter struct {
	mu    sync.Mutex
	limit int
	held  map[string]struct{}
}

func newSessionLimiter(limit int) *sessionLimiter {
	if limit <= 0 {
		limit = 1
	}
	return &sessionLimiter{limit: limit, held: make(map[string]struct{})}
}

// Acquire takes a slot for owner. When every slot is busy it calls evict to
// stop an idle owner and retries. evict must never be called with the limiter
// lock held: stopping a container releases a slot through Release.
func (l *sessionLimiter) Acquire(owner string, evict func() bool) error {
	if l == nil {
		return nil
	}
	for attempt := 0; ; attempt++ {
		l.mu.Lock()
		if _, ok := l.held[owner]; ok {
			l.mu.Unlock()
			return nil
		}
		if len(l.held) < l.limit {
			l.held[owner] = struct{}{}
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		// A bounded retry keeps a misbehaving evict from spinning forever.
		if attempt >= 64 || evict == nil || !evict() {
			return ErrSessionLimit
		}
	}
}

// Release frees owner's slot. Releasing an owner that holds no slot is a no-op.
func (l *sessionLimiter) Release(owner string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.held, owner)
	l.mu.Unlock()
}

// Held reports how many slots are currently owned.
func (l *sessionLimiter) Held() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.held)
}

func (a *application) sessionSlots() *sessionLimiter {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == nil {
		limit := a.cfg.Sessions.MaxSessions
		if limit <= 0 {
			limit = 1
		}
		a.sessions = newSessionLimiter(limit)
	}
	return a.sessions
}

// reserveSession takes the global session slot for chatID, closing an idle
// container owned by another chat first. The returned release function is
// idempotent and must be called once the container stops.
func (a *application) reserveSession(chatID int64) (func(), error) {
	lim := a.sessionSlots()
	key := strconv.FormatInt(chatID, 10)
	if err := lim.Acquire(key, func() bool { return a.evictIdleSession(chatID) }); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { lim.Release(key) }) }, nil
}

// evictIdleSession stops one idle chat container other than keep and reports
// whether it removed anything. A chat that is still running work is never
// evicted: the new task is refused instead of racing it.
func (a *application) evictIdleSession(keep int64) bool {
	a.mu.Lock()
	var victimID int64
	var victim *chatSession
	for id, chat := range a.chats {
		if id == keep || chat == nil {
			continue
		}
		_, _, _, _, busy := chat.detail()
		if busy {
			continue
		}
		victimID, victim = id, chat
		delete(a.chats, id)
		break
	}
	a.mu.Unlock()
	if victim == nil {
		return false
	}
	log.Printf("gateway: closing idle session %d to keep one session container", victimID)
	a.stopChat(victim)
	return true
}
