package inotify

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/abiosoft/colima/util"
	"github.com/rjeczalik/notify"
	"github.com/sirupsen/logrus"
)

type dirWatcher interface {
	// Watch watches directories recursively for changes and sends message via c on
	// modifications to files within the watched directories.
	//
	// Watch returns immediately and runs the watcher in the background.
	// An error is returned when the watcher can not be started in background.
	//
	// The watcher terminates on fatal error or when ctx is done.
	Watch(ctx context.Context, dirs []string, c chan<- modEvent) error
}

type defaultWatcher struct {
	log      *logrus.Entry
	mu       sync.Mutex
	prevDone chan struct{}
}

// Watch implements dirWatcher
func (d *defaultWatcher) Watch(ctx context.Context, dirs []string, mod chan<- modEvent) error {
	log := d.log

	// Serialize watcher transitions so the previous watcher's notify.Stop
	// finishes before the next watcher registers new watches. Otherwise
	// rjeczalik/notify v0.9.3 can unwatch a parent directory when stopping an
	// older child watch (see #1666).
	d.mu.Lock()
	prev := d.prevDone
	done := make(chan struct{})
	d.prevDone = done
	d.mu.Unlock()

	if prev != nil {
		<-prev
	}
	if err := ctx.Err(); err != nil {
		close(done)
		return err
	}

	c := make(chan notify.EventInfo, 1)

	for _, dir := range dirs {
		dir, err := util.CleanPath(dir)
		if err != nil {
			notify.Stop(c)
			close(done)
			return fmt.Errorf("invalid directory: %w", err)
		}
		err = notify.Watch(dir+"...", c, notify.Write)
		if err != nil {
			notify.Stop(c)
			close(done)
			return fmt.Errorf("error watching directory recursively '%s': %w", dir, err)
		}
	}

	go func(ctx context.Context, c chan notify.EventInfo, mod chan<- modEvent) {
		defer func() {
			notify.Stop(c)
			close(done)
		}()

		for {
			select {

			case <-ctx.Done():
				log.Trace("stopping watcher")
				if err := ctx.Err(); err != nil {
					log.Trace(fmt.Errorf("error found in ctx: %w", err))
					return
				}

			case e := <-c:
				path := e.Path()

				log.Tracef("received event %s for %s", e.Event().String(), path)

				stat, err := os.Stat(path)
				if err != nil {
					log.Trace(fmt.Errorf("unable to stat inotify file '%s': %w", path, err))
					continue
				}

				if stat.IsDir() {
					log.Tracef("'%s' is directory, ignoring.", path)
					continue
				}

				// send modification event
				select {
				case mod <- modEvent{path: path, FileMode: stat.Mode()}:
				case <-ctx.Done():
					return
				}
			}
		}
	}(ctx, c, mod)

	return nil
}

var _ dirWatcher = (*defaultWatcher)(nil)
