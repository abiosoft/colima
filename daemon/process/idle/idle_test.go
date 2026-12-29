package idle

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func TestHasRunningContainers(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var body atomic.Value
	body.Store(`[]`)

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/containers/json" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body.Load().(string)))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	busy, err := hasRunningContainers(context.Background(), sock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if busy {
		t.Fatalf("expected idle when no containers are running")
	}

	body.Store(`[{"Id":"abc123"}]`)
	busy, err = hasRunningContainers(context.Background(), sock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !busy {
		t.Fatalf("expected busy when a container is running")
	}
}

func TestWatchStopsAfterIdleTimeout(t *testing.T) {
	p := &idleProcess{log: logrus.NewEntry(logrus.New())}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	current := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	now := func() time.Time {
		current = current.Add(10 * time.Millisecond)
		return current
	}

	var stopped atomic.Int32
	err := p.watch(
		ctx,
		15*time.Millisecond,
		2*time.Millisecond,
		func(context.Context) (bool, error) { return false, nil },
		func(context.Context) error {
			stopped.Add(1)
			return nil
		},
		now,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stopped.Load() != 1 {
		t.Fatalf("expected stop to be called once, got %d", stopped.Load())
	}
}

func TestWatchResetsOnActivityAndError(t *testing.T) {
	p := &idleProcess{log: logrus.NewEntry(logrus.New())}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var step atomic.Int32
	var stopped atomic.Int32
	err := p.watch(
		ctx,
		20*time.Millisecond,
		2*time.Millisecond,
		func(context.Context) (bool, error) {
			switch step.Add(1) {
			case 1:
				return false, nil
			case 2:
				return true, nil
			case 3:
				return false, nil
			case 4:
				return false, net.ErrClosed
			case 5:
				cancel()
				return false, nil
			default:
				return false, nil
			}
		},
		func(context.Context) error {
			stopped.Add(1)
			return nil
		},
		time.Now,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stopped.Load() != 0 {
		t.Fatalf("expected stop not to be called, got %d", stopped.Load())
	}
}
