package inotify

import (
	"context"
	"testing"
	"time"
)

func Test_sendModEventCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// No receiver: a cancelled context must unblock the send instead of
	// leaving the watcher goroutine stuck (or panicking on a closed mod).
	mod := make(chan modEvent)
	done := make(chan bool, 1)
	go func() {
		done <- sendModEvent(ctx, mod, modEvent{path: "/tmp/file"})
	}()

	select {
	case sent := <-done:
		if sent {
			t.Error("sendModEvent() = true, want false for cancelled context")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sendModEvent() did not return after context cancellation")
	}
}

func Test_sendModEventDelivers(t *testing.T) {
	mod := make(chan modEvent, 1)
	if !sendModEvent(context.Background(), mod, modEvent{path: "/tmp/file"}) {
		t.Fatal("sendModEvent() = false, want true")
	}
	if ev := <-mod; ev.path != "/tmp/file" {
		t.Errorf("received path = %q, want %q", ev.path, "/tmp/file")
	}
}
