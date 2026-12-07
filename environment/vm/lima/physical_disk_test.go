package lima

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abiosoft/colima/config"
)

func TestNewPhysicalDiskRuntimeDefaults(t *testing.T) {
	config.SetProfile("physical-test")
	defer config.SetProfile("default")

	runtime, err := newPhysicalDiskRuntime(2, config.PhysicalDisk{
		Name:     "src",
		Device:   "/dev/disk0s6",
		FSType:   "ext4",
		Writable: true,
		HostAccess: config.PhysicalDiskHostAccess{
			Enabled: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if runtime.RawDevice != "/dev/rdisk0s6" {
		t.Fatalf("RawDevice = %q, want /dev/rdisk0s6", runtime.RawDevice)
	}
	if runtime.Backend != "nbd" {
		t.Fatalf("Backend = %q, want nbd", runtime.Backend)
	}
	if runtime.MountPoint != "/mnt/colima/physical/src" {
		t.Fatalf("MountPoint = %q", runtime.MountPoint)
	}
	if runtime.HostAccess.Driver != "nfs" {
		t.Fatalf("HostAccess.Driver = %q, want nfs", runtime.HostAccess.Driver)
	}
	if runtime.HostAccess.MountPoint != "/Volumes/Colima/src" {
		t.Fatalf("HostAccess.MountPoint = %q", runtime.HostAccess.MountPoint)
	}
	if runtime.nbdDevice != "/dev/nbd2" {
		t.Fatalf("nbdDevice = %q, want /dev/nbd2", runtime.nbdDevice)
	}
	if runtime.nbdGuestPort != physicalDiskGuestNBDPortBase+2 {
		t.Fatalf("nbdGuestPort = %d", runtime.nbdGuestPort)
	}
	if runtime.guestDevice != "" {
		t.Fatalf("guestDevice = %q, want empty for nbd", runtime.guestDevice)
	}
	if filepath.Base(runtime.stateDir) != "src" {
		t.Fatalf("stateDir = %q", runtime.stateDir)
	}
}

func TestNewPhysicalDiskRuntimeVZ(t *testing.T) {
	config.SetProfile("physical-test")
	defer config.SetProfile("default")

	runtime, err := newPhysicalDiskRuntime(0, config.PhysicalDisk{
		Name:    "src",
		Device:  "/dev/disk0s6",
		Backend: "vz",
	})
	if err != nil {
		t.Fatal(err)
	}

	if runtime.Backend != "vz" {
		t.Fatalf("Backend = %q, want vz", runtime.Backend)
	}
	if runtime.guestDevice != "/dev/disk/by-id/virtio-disk0s6" {
		t.Fatalf("guestDevice = %q, want /dev/disk/by-id/virtio-disk0s6", runtime.guestDevice)
	}
}

func TestPhysicalDiskGuestBlockDeviceID(t *testing.T) {
	if got := physicalDiskGuestBlockDeviceID("/dev/disk4s1"); got != "disk4s1" {
		t.Fatalf("id = %q, want disk4s1", got)
	}
	if got := physicalDiskGuestBlockDeviceID("/dev/disk123456789s123456789"); got != "disk123456789s123456" {
		t.Fatalf("id = %q, want truncated Lima VZ id", got)
	}
}

func TestDiskutilMounted(t *testing.T) {
	if !diskutilMounted("Mounted:                   Yes\n") {
		t.Fatal("Mounted: Yes was not detected")
	}
	if diskutilMounted("Mounted:                   No\n") {
		t.Fatal("Mounted: No was detected as mounted")
	}
}

func TestPhysicalDiskNFSSourcePath(t *testing.T) {
	source, err := physicalDiskNFSSourcePath("/mnt/colima/physical/src")
	if err != nil {
		t.Fatal(err)
	}
	if source != "/src" {
		t.Fatalf("source = %q, want /src", source)
	}

	if _, err := physicalDiskNFSSourcePath("/mnt/src"); err == nil {
		t.Fatal("expected error for mount point outside NFS root")
	}
}

func TestSupportsSafeVZBlockDevices(t *testing.T) {
	createHelp := "      --block-device strings       Host block devices to attach (macOS VZ), e.g. /dev/disk4\n"
	sudoersHelpV23 := "      --block-device strings   include the macOS VZ host block-device helper for the current user and comma-separated devices\n"
	if !supportsSafeVZBlockDevices(createHelp, sudoersHelpV23) {
		t.Fatal("expected Lima 2.3.0-beta.1 help output to be accepted")
	}

	if supportsSafeVZBlockDevices("", sudoersHelpV23) {
		t.Fatal("expected missing create --block-device to be rejected")
	}

	if supportsSafeVZBlockDevices(createHelp, "      --check   check that the sudoers file is up-to-date\n") {
		t.Fatal("expected missing sudoers --block-device to be rejected")
	}

	if supportsSafeVZBlockDevices(createHelp, "      --block-device   include the macOS VZ host block-device helper\n") {
		t.Fatal("expected legacy boolean sudoers --block-device without device argument to be rejected")
	}
}

func TestLimaVersionAtLeastStr(t *testing.T) {
	tests := []struct {
		version string
		min     string
		want    bool
	}{
		{"v2.3.1", "2.3.0", true},
		{"2.3.0", "2.3.0", true},
		{"v2.2.1", "2.3.0", false},
		{"v2.10.0", "2.3.0", true},
		// Pre-release suffixes are ignored; the VZ block-device feature already
		// exists in the 2.3.0 pre-releases.
		{"v2.3.0-beta.1", "2.3.0", true},
		{"v2.3.0-rc.0", "2.3.0", true},
		{"v2.2.0-beta.0", "2.3.0", false},
		{"garbage", "2.3.0", false},
		{"", "2.3.0", false},
		{"v2.3.1", "", false},
	}
	for _, tt := range tests {
		if got := limaVersionAtLeastStr(tt.version, tt.min); got != tt.want {
			t.Errorf("limaVersionAtLeastStr(%q, %q) = %v, want %v", tt.version, tt.min, got, tt.want)
		}
	}
}

func TestPhysicalDiskDetachScript(t *testing.T) {
	config.SetProfile("physical-test")
	defer config.SetProfile("default")

	runtime, err := newPhysicalDiskRuntime(0, config.PhysicalDisk{
		Name:       "src",
		Device:     "/dev/disk0s6",
		Backend:    "nbd",
		MountPoint: "/mnt/colima/physical/src",
	})
	if err != nil {
		t.Fatal(err)
	}
	script := physicalDiskDetachScript(runtime)

	// The NBD device must only be disconnected after the filesystem was
	// unmounted, so a busy writable mount is never yanked out from under.
	umountIdx := strings.Index(script, `umount "$mount_point"`)
	nbdIdx := strings.Index(script, "nbd-client -d")
	if umountIdx < 0 || nbdIdx < 0 || umountIdx > nbdIdx {
		t.Fatal("expected umount before nbd-client -d in the NBD detach script")
	}
	// The shared NFSv4 pseudo-root export must use a name no disk name can
	// produce (disk names must start with a letter or digit), so it can never
	// collide with a per-disk export file.
	if !strings.Contains(script, "colima-physical-_root.exports") {
		t.Fatal("expected the _root exports file name in the detach script")
	}

	// The vz backend has no NBD device to disconnect.
	runtime.Backend = "vz"
	if strings.Contains(physicalDiskDetachScript(runtime), "nbd-client") {
		t.Fatal("expected no nbd-client handling for the vz backend")
	}
}

// TestSSHForwardPIDScanCommand runs the generated pid-scan pipeline against a
// fake ps output. It regression-tests both the shell quoting (a missing space
// makes awk fail with "no program given") and the exact target match (a
// similar instance name must not be selected).
func TestSSHForwardPIDScanCommand(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "tunnel.pid")

	// The similar name comes first: with a substring match it would be picked;
	// only the exact final-argument match may win.
	fakePS := "#!/bin/sh\ncat <<'PS'\n" +
		"222 ssh -R 10809:/run/x.sock -N lima-colima-extra\n" +
		"111 ssh -F /x -R 10809:/run/x.sock -N lima-colima\n" +
		"333 nginx -R 10809:/run/x.sock lima-colima\n" +
		"PS\n"
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(fakePS), 0755); err != nil {
		t.Fatal(err)
	}

	cmd := sshForwardPIDScanCommand("10809:/run/x.sock", "lima-colima", pidFile)
	scan := exec.Command("sh", "-c", cmd)
	scan.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := scan.CombinedOutput(); err != nil {
		t.Fatalf("scan command failed: %v\noutput: %s\ncmd: %s", err, out, cmd)
	}

	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("pid file not written: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != "111" {
		t.Fatalf("pid = %q, want 111 (exact target match, not the similar name)", got)
	}
}
