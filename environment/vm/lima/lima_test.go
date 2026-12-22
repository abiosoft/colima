package lima

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/abiosoft/colima/config"
)

// Regression test for #1691: the resume path never stored the config, so
// Restart() refused with "cannot restart, VM not previously started" for
// every resumed VM. resume() (and the already-running branch) now store the
// config via rememberConfig, like the fresh-create path always did.
func Test_rememberConfigEnablesRestart(t *testing.T) {
	vm := &limaVM{}

	// Without a stored config, Restart must refuse.
	err := vm.Restart(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not previously started") {
		t.Fatalf("Restart without stored config: got err %v, want 'not previously started'", err)
	}
	if !vm.conf.Empty() {
		t.Fatalf("conf should start empty, got %+v", vm.conf)
	}

	conf := config.Config{Runtime: "docker", CPU: 2, Disk: 60}
	vm.rememberConfig(conf)

	if vm.conf.Empty() {
		t.Fatal("conf still empty after rememberConfig; Restart would refuse on a resumed VM")
	}
	if !reflect.DeepEqual(vm.conf, conf) {
		t.Fatalf("stored conf = %+v, want %+v", vm.conf, conf)
	}

	// A later start with a different config replaces the stored one, so
	// Restart reuses the most recent start's config.
	updated := config.Config{Runtime: "containerd", CPU: 4, Disk: 100}
	vm.rememberConfig(updated)
	if !reflect.DeepEqual(vm.conf, updated) {
		t.Fatalf("stored conf after second start = %+v, want %+v", vm.conf, updated)
	}
}
