package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newLimitApp builds an application whose only wired state is the global
// session budget. stopChat on a chat without a container is a no-op beyond
// returning the slot, so these tests need no Docker.
func newLimitApp(limit int, chats map[int64]*chatSession) *application {
	if chats == nil {
		chats = make(map[int64]*chatSession)
	}
	return &application{chats: chats, sessions: newSessionLimiter(limit)}
}

func TestReserveSessionEvictsIdleChat(t *testing.T) {
	idle := &chatSession{state: "done"}
	app := newLimitApp(1, map[int64]*chatSession{99: idle})

	releaseIdle, err := app.reserveSession(99)
	if err != nil {
		t.Fatalf("reserve idle chat: %v", err)
	}
	// A live container carries its slot on the chat, so stopping the chat is
	// what returns the slot to the global budget.
	idle.release = releaseIdle
	if app.sessions.Held() != 1 {
		t.Fatalf("held=%d want 1", app.sessions.Held())
	}

	release, err := app.reserveSession(7)
	if err != nil {
		t.Fatalf("reserve second chat: %v", err)
	}
	if releaseIdle != nil {
		// Idempotent: the eviction already returned this slot.
		releaseIdle()
	}
	if app.sessions.Held() != 1 {
		t.Fatalf("held=%d want 1 after eviction", app.sessions.Held())
	}
	if _, ok := app.chats[99]; ok {
		t.Fatal("idle chat 99 should have been closed")
	}
	release()
	if app.sessions.Held() != 0 {
		t.Fatalf("held=%d want 0 after release", app.sessions.Held())
	}
}

func TestReserveSessionRefusesWhileAnotherChatRuns(t *testing.T) {
	busy := &chatSession{busy: true, state: "running"}
	app := newLimitApp(1, map[int64]*chatSession{1: busy})
	release, err := app.reserveSession(1)
	if err != nil {
		t.Fatalf("reserve running chat: %v", err)
	}
	defer release()

	if _, err := app.reserveSession(2); !errors.Is(err, ErrSessionLimit) {
		t.Fatalf("reserve while busy=%v want ErrSessionLimit", err)
	}
	if _, ok := app.chats[1]; !ok {
		t.Fatal("a busy chat must never be evicted")
	}
	if app.sessions.Held() != 1 {
		t.Fatalf("held=%d want 1", app.sessions.Held())
	}
}

// TestConcurrentReservesNeverExceedOneContainer is the Rule 7 guarantee: two
// chats asking at the same time can never hold two session containers.
func TestConcurrentReservesNeverExceedOneContainer(t *testing.T) {
	const workers = 8
	app := newLimitApp(1, nil)

	var live, peak int32
	var started sync.WaitGroup
	started.Add(workers)
	for i := 0; i < workers; i++ {
		go func(chatID int64) {
			defer started.Done()
			deadline := time.Now().Add(2 * time.Second)
			for {
				release, err := app.reserveSession(chatID)
				if err == nil {
					n := atomic.AddInt32(&live, 1)
					for {
						old := atomic.LoadInt32(&peak)
						if n <= old || atomic.CompareAndSwapInt32(&peak, old, n) {
							break
						}
					}
					time.Sleep(5 * time.Millisecond)
					atomic.AddInt32(&live, -1)
					release()
					return
				}
				if !errors.Is(err, ErrSessionLimit) || time.Now().After(deadline) {
					t.Errorf("chat %d reserve: %v", chatID, err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}(int64(i + 1))
	}
	started.Wait()

	if peak > 1 {
		t.Fatalf("peak concurrent containers=%d want 1", peak)
	}
	if live != 0 {
		t.Fatalf("leaked containers: live=%d", live)
	}
	if app.sessions.Held() != 0 {
		t.Fatalf("leaked slots: held=%d", app.sessions.Held())
	}
}
