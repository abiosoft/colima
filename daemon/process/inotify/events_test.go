package inotify

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func Test_syncEventCmd(t *testing.T) {
	tests := []struct {
		name string
		ev   modEvent
		want []string
	}{
		{
			name: "regular file",
			ev:   modEvent{path: "/Users/someone/project/main.go", FileMode: 0o644},
			want: []string{"sudo", "/bin/sh", "-c", syncEventScript, "sh", "644", "/Users/someone/project/main.go"},
		},
		{
			name: "path with spaces and quotes stays a single argument",
			ev:   modEvent{path: `/Users/someone/my "project"/a b.go`, FileMode: 0o755},
			want: []string{"sudo", "/bin/sh", "-c", syncEventScript, "sh", "755", `/Users/someone/my "project"/a b.go`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := syncEventCmd(tt.ev); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("syncEventCmd() = %q, want %q", got, tt.want)
			}
		})
	}
}

func Test_defaultWatcher_childThenParentKeepsReceivingEvents(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "docker", "nginx")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "app.txt")
	if err := os.WriteFile(target, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &defaultWatcher{log: logrus.NewEntry(logrus.New())}
	mod := make(chan modEvent, 16)

	// First watch only the subdirectory, then cancel it and watch the parent
	// directory (matching the sequence in #1666).
	ctx1, cancel1 := context.WithCancel(t.Context())
	if err := w.Watch(ctx1, []string{child}, mod); err != nil {
		t.Fatal(err)
	}
	cancel1()

	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	if err := w.Watch(ctx2, []string{parent}, mod); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := os.WriteFile(target, []byte("updated\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-mod:
			if ev.path == target {
				return
			}
		case <-time.After(150 * time.Millisecond):
		}
	}
	t.Fatalf("expected modification event for %s after switching watch from child to parent", target)
}
