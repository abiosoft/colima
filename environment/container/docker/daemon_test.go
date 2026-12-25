package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/abiosoft/colima/cli"
	"github.com/abiosoft/colima/environment"
	"github.com/abiosoft/colima/environment/guest/systemctl"
)

func TestDisableLiveRestore(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantOK  bool
		wantErr bool
	}{
		{name: "enabled", in: `{"live-restore": true, "max-concurrent-downloads": 3, "default-shm-size": 1000000000000000000000}`, wantOK: true},
		{name: "disabled", in: `{"live-restore": false}`},
		{name: "absent", in: `{"features": {"buildkit": true}}`},
		{name: "not a bool", in: `{"live-restore": "true"}`},
		{name: "invalid", in: `{`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, ok, err := disableLiveRestore([]byte(tt.in))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			// the key must stay, set to false: dockerd ignores a reloaded option that is absent
			if got := liveRestoreSetting(t, string(out)); got != "false" {
				t.Errorf("live-restore = %s, want false", got)
			}
			// other settings are kept as written, including numbers float64 would mangle
			for _, want := range []string{`"max-concurrent-downloads": 3`, `"default-shm-size": 1000000000000000000000`} {
				if !strings.Contains(string(out), want) {
					t.Errorf("output lost %s: %s", want, out)
				}
			}
		})
	}
}

// liveRestoreSetting returns the live-restore value of a daemon.json, or "unset".
func liveRestoreSetting(t *testing.T, daemonJSON string) string {
	t.Helper()
	var conf map[string]any
	if err := json.Unmarshal([]byte(daemonJSON), &conf); err != nil {
		t.Fatalf("invalid daemon.json written: %v", err)
	}
	v, ok := conf["live-restore"]
	if !ok {
		return "unset"
	}
	return fmt.Sprint(v)
}

// fakeGuest records the guest calls of the docker stop sequence.
type fakeGuest struct {
	environment.GuestActions // unused methods panic
	t                        *testing.T
	file                     string
	liveRestore              bool // what dockerd reports
	reloadApplies            bool // whether a reload makes dockerd pick up daemon.json
	appliedAfterPolls        int  // polls before dockerd reports the reloaded value
	pendingLiveRestore       *bool
	failWrite, failStop      bool
	calls                    []string
}

func (f *fakeGuest) Read(string) (string, error) { return f.file, nil }

func (f *fakeGuest) Write(_ string, body []byte) error {
	if f.failWrite {
		f.calls = append(f.calls, "write failed")
		return errors.New("write failed")
	}
	f.file = string(body)
	f.calls = append(f.calls, "write live-restore="+liveRestoreSetting(f.t, f.file))
	return nil
}

func (f *fakeGuest) Run(args ...string) error {
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	switch {
	case strings.HasSuffix(cmd, "reload docker.service") && f.reloadApplies:
		v := liveRestoreSetting(f.t, f.file) == "true"
		f.pendingLiveRestore = &v
	case strings.HasSuffix(cmd, "stop docker.service") && f.failStop:
		return errors.New("stop failed")
	}
	return nil
}

func (f *fakeGuest) RunQuiet(args ...string) error { return f.Run(args...) }

func (f *fakeGuest) RunOutput(args ...string) (string, error) {
	// dockerd applies a reload asynchronously, after appliedAfterPolls polls
	if f.pendingLiveRestore != nil {
		if f.appliedAfterPolls == 0 {
			f.liveRestore, f.pendingLiveRestore = *f.pendingLiveRestore, nil
		} else {
			f.appliedAfterPolls--
		}
	}
	f.calls = append(f.calls, "docker info: live-restore="+fmt.Sprint(f.liveRestore))
	return fmt.Sprint(f.liveRestore), nil
}

func TestStopWithoutLiveRestore(t *testing.T) {
	liveRestorePollInterval, liveRestorePolls = 0, 3
	const enabled = `{"live-restore": true}`
	tests := []struct {
		name      string
		guest     fakeGuest
		wantCalls []string
		wantErr   bool
	}{
		{
			name:  "live-restore enabled",
			guest: fakeGuest{file: enabled, liveRestore: true, reloadApplies: true},
			wantCalls: []string{
				"write live-restore=false",
				"sudo systemctl reload docker.service",
				"docker info: live-restore=false",
				"sudo systemctl stop docker.service",
				"write live-restore=true",
			},
		},
		{
			// the stop must wait until dockerd has applied the reload
			name:  "reload applied late",
			guest: fakeGuest{file: enabled, liveRestore: true, reloadApplies: true, appliedAfterPolls: 2},
			wantCalls: []string{
				"write live-restore=false",
				"sudo systemctl reload docker.service",
				"docker info: live-restore=true",
				"docker info: live-restore=true",
				"docker info: live-restore=false",
				"sudo systemctl stop docker.service",
				"write live-restore=true",
			},
		},
		{
			// the stop must still happen, and daemon.json be put back
			name:  "reload not applied",
			guest: fakeGuest{file: enabled, liveRestore: true},
			wantCalls: []string{
				"write live-restore=false",
				"sudo systemctl reload docker.service",
				"docker info: live-restore=true",
				"docker info: live-restore=true",
				"docker info: live-restore=true",
				"sudo systemctl stop docker.service",
				"write live-restore=true",
			},
		},
		{
			name:      "write fails",
			guest:     fakeGuest{file: enabled, liveRestore: true, failWrite: true},
			wantCalls: []string{"write failed", "sudo systemctl stop docker.service"},
		},
		{
			name:  "stop fails",
			guest: fakeGuest{file: enabled, liveRestore: true, reloadApplies: true, failStop: true},
			wantCalls: []string{
				"write live-restore=false",
				"sudo systemctl reload docker.service",
				"docker info: live-restore=false",
				"sudo systemctl stop docker.service",
				"write live-restore=true",
			},
			wantErr: true,
		},
		{
			name:      "live-restore disabled",
			guest:     fakeGuest{file: `{"features": {"buildkit": true}}`},
			wantCalls: []string{"sudo systemctl stop docker.service"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := tt.guest
			g.t = t
			original := g.file
			d := dockerRuntime{guest: &g, systemctl: systemctl.New(&g), CommandChain: cli.New(Name)}

			err := d.stopWithoutLiveRestore(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got, want := strings.Join(g.calls, "\n"), strings.Join(tt.wantCalls, "\n"); got != want {
				t.Errorf("calls:\n%s\nwant:\n%s", got, want)
			}
			if g.file != original {
				t.Errorf("daemon.json not restored: %s", g.file)
			}
		})
	}
}
