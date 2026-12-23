package core

import (
	"strings"
	"testing"

	"github.com/abiosoft/colima/environment"
)

type fakeGuest struct {
	environment.GuestActions
	commands []string
}

func (f *fakeGuest) Run(args ...string) error {
	f.commands = append(f.commands, strings.Join(args, " "))
	return nil
}

func (f *fakeGuest) RunQuiet(...string) error { return nil }

func TestSetupBinfmt(t *testing.T) {
	tests := []struct {
		arch environment.Arch
		want string
	}{
		{arch: environment.AARCH64, want: "binfmt --install 386,amd64"},
		{arch: environment.X8664, want: "binfmt --install arm64"},
	}
	for _, tt := range tests {
		t.Run(string(tt.arch), func(t *testing.T) {
			guest := &fakeGuest{}
			if err := SetupBinfmt(nil, guest, tt.arch); err != nil {
				t.Fatal(err)
			}
			if len(guest.commands) != 1 {
				t.Fatalf("expected 1 command, got %d: %v", len(guest.commands), guest.commands)
			}
			if !strings.HasSuffix(guest.commands[0], tt.want) {
				t.Errorf("command = %q, want suffix %q", guest.commands[0], tt.want)
			}
		})
	}
}
