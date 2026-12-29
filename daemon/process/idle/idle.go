package idle

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/abiosoft/colima/daemon/process"
	"github.com/sirupsen/logrus"
)

const (
	Name                 = "idle"
	defaultCheckInterval = 30 * time.Second
	defaultHTTPTimeout   = 5 * time.Second
)

// Args configures the idle watcher background process.
type Args struct {
	Timeout  time.Duration
	Interval time.Duration
	Socket   string
	Stop     func(context.Context) error
}

// CtxKeyArgs returns the context key for idle watcher Args.
func CtxKeyArgs() any { return struct{ name string }{name: "idle_args"} }

// New returns an idle watcher process.
func New() process.Process {
	return &idleProcess{
		log: logrus.WithField("context", Name),
	}
}

var _ process.Process = (*idleProcess)(nil)

type idleProcess struct {
	log *logrus.Entry
}

// Alive implements process.Process.
func (*idleProcess) Alive(ctx context.Context) error {
	daemonRunning, _ := ctx.Value(process.CtxKeyDaemon()).(bool)
	if daemonRunning {
		return nil
	}
	return fmt.Errorf("idle watcher not running")
}

// Dependencies implements process.Process.
func (*idleProcess) Dependencies() (deps []process.Dependency, root bool) {
	return nil, false
}

// Name implements process.Process.
func (*idleProcess) Name() string {
	return Name
}

// Start implements process.Process.
func (p *idleProcess) Start(ctx context.Context) error {
	args, ok := ctx.Value(CtxKeyArgs()).(Args)
	if !ok {
		return fmt.Errorf("args missing in context")
	}
	if args.Timeout <= 0 {
		return fmt.Errorf("invalid idle timeout: %s", args.Timeout)
	}
	if args.Socket == "" {
		return fmt.Errorf("docker socket path is required")
	}
	if args.Stop == nil {
		return fmt.Errorf("stop function is required")
	}

	interval := args.Interval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	if interval > args.Timeout {
		interval = args.Timeout
	}

	p.log.Infof("watching for idle VM (timeout: %s, interval: %s)", args.Timeout, interval)

	return p.watch(ctx, args.Timeout, interval, func(ctx context.Context) (bool, error) {
		return hasRunningContainers(ctx, args.Socket)
	}, args.Stop, time.Now)
}

func (p *idleProcess) watch(
	ctx context.Context,
	timeout time.Duration,
	interval time.Duration,
	isBusy func(context.Context) (bool, error),
	stop func(context.Context) error,
	now func() time.Time,
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var idleSince time.Time

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			busy, err := isBusy(ctx)
			if err != nil {
				// Fail open: never stop a VM whose runtime state cannot be checked.
				p.log.Debugf("idle check failed, resetting timer: %v", err)
				idleSince = time.Time{}
				continue
			}
			if busy {
				if !idleSince.IsZero() {
					p.log.Debug("activity detected, resetting idle timer")
					idleSince = time.Time{}
				}
				continue
			}

			ts := now()
			if idleSince.IsZero() {
				idleSince = ts
				continue
			}
			if ts.Sub(idleSince) >= timeout {
				p.log.Infof("VM idle for %s, stopping", timeout)
				if err := stop(ctx); err != nil {
					return fmt.Errorf("error stopping idle VM: %w", err)
				}
				return nil
			}
		}
	}
}

func hasRunningContainers(ctx context.Context, socketPath string) (bool, error) {
	client := &http.Client{
		Timeout: defaultHTTPTimeout,
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dialCtx, "unix", socketPath)
			},
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/containers/json", nil)
	if err != nil {
		return false, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected docker API status: %d", resp.StatusCode)
	}

	var containers []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&containers); err != nil {
		return false, err
	}
	return len(containers) > 0, nil
}
