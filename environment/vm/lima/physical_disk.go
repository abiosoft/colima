package lima

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-semver/semver"
	"github.com/sirupsen/logrus"

	"github.com/abiosoft/colima/config"
	"github.com/abiosoft/colima/environment/vm/lima/limaconfig"
	"github.com/abiosoft/colima/environment/vm/lima/limautil"
	"github.com/abiosoft/colima/util"
)

//go:embed physical_disk.sh
var physicalDiskScript string

const (
	physicalDiskGuestNBDPortBase = 10809
	physicalDiskNFSPort          = 2049
	physicalDiskNFSRoot          = "/mnt/colima/physical"
	// physicalDiskHostRunDir is a root-owned, reboot-cleared location for the
	// qemu-nbd pid file and unix socket. Unprivileged code cannot plant symlinks
	// there, and stale pids do not survive a reboot.
	physicalDiskHostRunDir = "/private/var/run"
	// physicalDiskMinLimaVersion is the first Lima release with secure VZ
	// block-device support.
	physicalDiskMinLimaVersion = "2.3.0"
)

type physicalDiskRuntime struct {
	config.PhysicalDisk

	index        int
	nbdDevice    string
	guestDevice  string
	nbdGuestPort int
	nfsHostPort  int
	stateDir     string
}

func (l *limaVM) setupPhysicalDisks(ctx context.Context, conf config.Config) error {
	if len(conf.PhysicalDisks) == 0 {
		return nil
	}
	if !util.MacOS() {
		return fmt.Errorf("physical disks are only supported on macOS")
	}

	var runtimes []physicalDiskRuntime
	requiresNBD := false
	for i, disk := range conf.PhysicalDisks {
		runtime, err := newPhysicalDiskRuntime(i, disk)
		if err != nil {
			return err
		}
		runtimes = append(runtimes, runtime)
		if runtime.Backend == "nbd" {
			requiresNBD = true
		}
	}

	if requiresNBD {
		if err := util.AssertQemuNBD(); err != nil {
			return err
		}
	}

	for _, runtime := range runtimes {
		if err := l.setupPhysicalDisk(ctx, runtime); err != nil {
			return err
		}
	}
	return nil
}

func (l *limaVM) assertPhysicalDiskBackends(conf config.Config) error {
	if len(conf.PhysicalDisks) == 0 {
		return nil
	}
	if !util.MacOS() {
		return fmt.Errorf("physical disks are only supported on macOS")
	}

	requiresNBD := false
	checkedVZSupport := false
	for i, disk := range conf.PhysicalDisks {
		runtime, err := newPhysicalDiskRuntime(i, disk)
		if err != nil {
			return err
		}
		switch runtime.Backend {
		case "nbd":
			requiresNBD = true
		case "vz":
			if l.limaConf.VMType != limaconfig.VZ {
				return fmt.Errorf("physicalDisks.%s backend vz requires vmType: vz", disk.Name)
			}
			if !util.MacOS14OrNewer() {
				return fmt.Errorf("physicalDisks.%s backend vz requires macOS 14 or newer", disk.Name)
			}
			if !checkedVZSupport {
				if !l.limaSupportsSafeVZBlockDevices() {
					return fmt.Errorf("physicalDisks.%s backend vz requires Lima %s or newer with secure macOS VZ block-device support; expected limactl create --help and limactl sudoers --help to expose per-device --block-device", disk.Name, physicalDiskMinLimaVersion)
				}
				checkedVZSupport = true
			}
		}
		if err := l.assertPhysicalDiskReservationAvailable(runtime); err != nil {
			return err
		}
		if err := l.assertPhysicalDiskReady(runtime); err != nil {
			return fmt.Errorf("physical disk %s is not ready: %w", disk.Name, err)
		}
	}

	if requiresNBD {
		if err := util.AssertQemuNBD(); err != nil {
			return err
		}
	}
	return nil
}

// limaSupportsSafeVZBlockDevices reports whether the installed Lima can attach
// host block devices to VZ guests securely. It requires Lima >= 2.3.0 and the
// per-device --block-device flags in the create/sudoers help output.
func (l *limaVM) limaSupportsSafeVZBlockDevices() bool {
	if !l.limaVersionAtLeast(physicalDiskMinLimaVersion) {
		return false
	}
	createHelp, err := l.host.RunOutput(limactl, "create", "--help")
	if err != nil {
		return false
	}
	sudoersHelp, err := l.host.RunOutput(limactl, "sudoers", "--help")
	if err != nil {
		return false
	}
	return supportsSafeVZBlockDevices(createHelp, sudoersHelp)
}

// limaVersionAtLeast reports whether the installed Lima version is at least min.
func (l *limaVM) limaVersionAtLeast(min string) bool {
	out, err := l.host.RunOutput(limactl, "info")
	if err != nil {
		return false
	}
	var values struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(out), &values); err != nil {
		return false
	}
	return limaVersionAtLeastStr(values.Version, min)
}

// limaVersionAtLeastStr compares a Lima version string against a minimum,
// ignoring any pre-release suffix (e.g. "2.3.0-rc.1").
func limaVersionAtLeastStr(version, min string) bool {
	parse := func(s string) (*semver.Version, bool) {
		s = strings.TrimPrefix(strings.SplitN(s, "-", 2)[0], "v")
		v, err := semver.NewVersion(s)
		return v, err == nil
	}
	minV, ok := parse(min)
	if !ok {
		return false
	}
	curV, ok := parse(version)
	if !ok {
		return false
	}
	return minV.Compare(*curV) <= 0
}

func supportsSafeVZBlockDevices(createHelp, sudoersHelp string) bool {
	return strings.Contains(createHelp, "--block-device") &&
		strings.Contains(sudoersHelp, "--block-device") &&
		(strings.Contains(sudoersHelp, "--block-device strings") || strings.Contains(sudoersHelp, "--block-device="))
}

func (l *limaVM) setupPhysicalDisk(ctx context.Context, disk physicalDiskRuntime) error {
	// Clear stale state from a previous interrupted startup.
	if err := l.stopPhysicalDisk(ctx, disk); err != nil {
		l.Logger(ctx).Warnln(fmt.Errorf("error cleaning up physical disk %s: %w", disk.Name, err))
	}

	// Reserve the device globally so two Colima profiles cannot attach the same
	// partition (which would corrupt a writable filesystem).
	if err := l.acquirePhysicalDiskReservation(disk); err != nil {
		return err
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = l.stopPhysicalDisk(ctx, disk)
		}
	}()

	if err := l.assertPhysicalDiskReady(disk); err != nil {
		return fmt.Errorf("physical disk %s is not ready: %w", disk.Name, err)
	}
	switch disk.Backend {
	case "nbd":
		if err := l.startPhysicalDiskNBD(disk); err != nil {
			return fmt.Errorf("error starting physical disk %s NBD backend: %w", disk.Name, err)
		}
		if err := l.startPhysicalDiskNBDTunnel(disk); err != nil {
			return fmt.Errorf("error starting physical disk %s NBD tunnel: %w", disk.Name, err)
		}
		if err := l.attachPhysicalDiskInGuest(disk, disk.nbdDevice); err != nil {
			return fmt.Errorf("error attaching physical disk %s in VM: %w", disk.Name, err)
		}
	case "vz":
		if err := l.attachPhysicalDiskInGuest(disk, disk.guestDevice); err != nil {
			return fmt.Errorf("error mounting physical disk %s in VM: %w", disk.Name, err)
		}
	default:
		return fmt.Errorf("unsupported physical disk backend %q", disk.Backend)
	}
	if err := l.assertPhysicalDiskBackendLive(disk); err != nil {
		return fmt.Errorf("error checking physical disk %s backend health: %w", disk.Name, err)
	}
	if disk.HostAccess.Enabled {
		if err := l.startPhysicalDiskNFSTunnel(disk); err != nil {
			return fmt.Errorf("error starting physical disk %s NFS tunnel: %w", disk.Name, err)
		}
		if err := l.mountPhysicalDiskOnHost(disk); err != nil {
			return fmt.Errorf("error mounting physical disk %s on host: %w", disk.Name, err)
		}
		if err := l.assertPhysicalDiskHostAccessLive(disk); err != nil {
			return fmt.Errorf("error checking physical disk %s host access health: %w", disk.Name, err)
		}
	}

	cleanup = false
	return nil
}

// preparePhysicalDisksForShutdown tears down guest- and host-visible physical
// disk state while the VM is still running: unmount the optional host NFS
// export, stop its tunnel, and unmount/detach inside the guest. Running this
// before the VM stops ensures a graceful shutdown can flush and unmount a
// writable filesystem even if an in-guest umount is busy.
func (l *limaVM) preparePhysicalDisksForShutdown(ctx context.Context, conf config.Config) error {
	var errs []string
	for i, disk := range conf.PhysicalDisks {
		runtime, err := newPhysicalDiskRuntime(i, disk)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if err := l.preparePhysicalDiskShutdown(ctx, runtime); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", runtime.Name, err))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// teardownPhysicalDisks removes host-side physical disk resources (SSH tunnels,
// qemu-nbd, the root-owned runtime directory, and the global device
// reservation). It must run after the VM has stopped.
func (l *limaVM) teardownPhysicalDisks(conf config.Config) error {
	var errs []string
	for i, disk := range conf.PhysicalDisks {
		runtime, err := newPhysicalDiskRuntime(i, disk)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if err := l.teardownPhysicalDisk(runtime); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", runtime.Name, err))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (l *limaVM) preparePhysicalDiskShutdown(ctx context.Context, disk physicalDiskRuntime) error {
	var errs []error
	if disk.HostAccess.Enabled {
		if err := l.unmountPhysicalDiskOnHost(disk); err != nil {
			errs = append(errs, err)
		}
	}
	if err := l.killNFSForward(disk); err != nil {
		errs = append(errs, err)
	}
	if l.Running(ctx) {
		if err := l.detachPhysicalDiskInGuest(disk); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (l *limaVM) teardownPhysicalDisk(disk physicalDiskRuntime) error {
	var errs []error
	if disk.Backend == "nbd" {
		if err := l.killNBDForward(disk); err != nil {
			errs = append(errs, err)
		}
		if err := l.killPhysicalDiskNBD(disk); err != nil {
			errs = append(errs, err)
		}
	}
	if err := releasePhysicalDiskReservation(disk); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// stopPhysicalDisk performs the full physical disk teardown. It is used for
// cleanup paths (e.g. a failed startup) where the VM may or may not be running.
func (l *limaVM) stopPhysicalDisk(ctx context.Context, disk physicalDiskRuntime) error {
	return errors.Join(l.preparePhysicalDiskShutdown(ctx, disk), l.teardownPhysicalDisk(disk))
}

func newPhysicalDiskRuntime(index int, disk config.PhysicalDisk) (physicalDiskRuntime, error) {
	if disk.RawDevice == "" {
		disk.RawDevice = strings.Replace(disk.Device, "/dev/disk", "/dev/rdisk", 1)
	}
	if disk.FSType == "" {
		disk.FSType = "auto"
	}
	disk.Backend = physicalDiskBackend(disk)
	if disk.MountPoint == "" {
		disk.MountPoint = filepath.Join(physicalDiskNFSRoot, disk.Name)
	}
	if disk.HostAccess.Enabled {
		if disk.HostAccess.Driver == "" {
			disk.HostAccess.Driver = "nfs"
		}
		if disk.HostAccess.MountPoint == "" {
			disk.HostAccess.MountPoint = filepath.Join("/Volumes/Colima", disk.Name)
		}
		if _, err := physicalDiskNFSSourcePath(disk.MountPoint); err != nil {
			return physicalDiskRuntime{}, err
		}
	}

	if disk.Backend != "nbd" && disk.Backend != "vz" {
		return physicalDiskRuntime{}, fmt.Errorf("unsupported physical disk backend %q", disk.Backend)
	}

	stateDir := filepath.Join(config.CurrentProfile().ConfigDir(), "physical-disks", disk.Name)
	return physicalDiskRuntime{
		PhysicalDisk: disk,
		index:        index,
		nbdDevice:    fmt.Sprintf("/dev/nbd%d", index),
		guestDevice:  physicalDiskGuestDevice(disk),
		nbdGuestPort: physicalDiskGuestNBDPortBase + index,
		stateDir:     stateDir,
	}, nil
}

func physicalDiskBackend(disk config.PhysicalDisk) string {
	if disk.Backend == "" || disk.Backend == "auto" {
		return "nbd"
	}
	return disk.Backend
}

func physicalDiskGuestDevice(disk config.PhysicalDisk) string {
	if physicalDiskBackend(disk) != "vz" {
		return ""
	}
	return filepath.Join("/dev/disk/by-id", "virtio-"+physicalDiskGuestBlockDeviceID(disk.Device))
}

func physicalDiskGuestBlockDeviceID(devicePath string) string {
	base := filepath.Base(devicePath)
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	id := b.String()
	if id == "" {
		id = "block-device"
	}
	if len(id) > 20 {
		id = id[:20]
	}
	return id
}

func (l *limaVM) assertPhysicalDiskReady(disk physicalDiskRuntime) error {
	hostDevice := disk.RawDevice
	hostDeviceField := "rawDevice"
	if disk.Backend == "vz" {
		hostDevice = disk.Device
		hostDeviceField = "device"
	}
	if _, err := os.Stat(hostDevice); err != nil {
		return fmt.Errorf("%s %s is not accessible: %w", hostDeviceField, hostDevice, err)
	}
	out, err := l.host.RunOutput("diskutil", "info", disk.Device)
	if err != nil {
		return err
	}
	if disk.Writable && diskutilMounted(out) {
		return fmt.Errorf("%s is mounted on macOS; unmount it before using writable physicalDisks", disk.Device)
	}
	return nil
}

// diskutilMounted reports whether diskutil reports the device as mounted on
// macOS. The plist output does not expose a mounted flag for Linux filesystem
// partitions, so the human-readable "Mounted:" line is parsed here.
func diskutilMounted(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Mounted:") {
			return strings.Contains(line, "Yes")
		}
	}
	return false
}

func (l *limaVM) startPhysicalDiskNBD(disk physicalDiskRuntime) error {
	// User-owned state directory for the qemu-nbd log.
	if err := os.MkdirAll(disk.stateDir, 0755); err != nil {
		return err
	}
	qemuNBD, err := exec.LookPath("qemu-nbd")
	if err != nil {
		return err
	}

	socket := disk.nbdSocketPath()
	pidFile := disk.qemuPidFile()
	logFile := disk.qemuLogFile()
	runDir := disk.hostStateDir()

	// Privileged setup: create the root-owned runtime directory, remove a stale
	// socket/pid file, and kill any qemu-nbd already serving this exact raw
	// device (matched on the final argument, so /dev/rdisk0s1 does not match
	// /dev/rdisk0s10).
	setupScript := strings.Join([]string{
		"set -eu",
		fmt.Sprintf("sudo install -d -o root -g wheel -m 0755 %s", shellQuote(runDir)),
		fmt.Sprintf("sudo rm -f %s %s", shellQuote(socket), shellQuote(pidFile)),
		fmt.Sprintf("raw_device=%s", shellQuote(disk.RawDevice)),
		fmt.Sprintf("qemu_nbd=%s", shellQuote(qemuNBD)),
		`ps axww -o pid= -o command= | awk -v raw="$raw_device" -v qemu="$qemu_nbd" '{ pid=$1; $1=""; sub(/^ +/, ""); if (index($0, qemu) == 1 && $NF == raw) print pid }' | while read -r pid; do sudo kill "$pid" >/dev/null 2>&1 || true; done`,
	}, "\n")
	if err := l.host.RunInteractive("sh", "-c", setupScript); err != nil {
		return appendPhysicalDiskLog(err, logFile, "qemu-nbd setup")
	}

	// Start qemu-nbd on a unix socket. The log file is opened by the user's
	// shell (not by root) so a planted symlink cannot redirect root writes, and
	// the pid file lives in the root-owned runtime directory.
	args := []string{
		qemuNBD,
		"--fork",
		"--persistent",
		"--format=raw",
		"--cache=none",
		"--socket=" + socket,
		"--pid-file=" + pidFile,
	}
	if !disk.Writable {
		args = append(args, "--read-only")
	}
	args = append(args, disk.RawDevice)
	startCmd := "sudo " + shellJoin(args) + " >" + shellQuote(logFile) + " 2>&1"
	if err := l.host.RunInteractive("sh", "-c", startCmd); err != nil {
		return appendPhysicalDiskLog(err, logFile, "qemu-nbd")
	}

	// Wait for the socket, then restrict it to the current user so no other
	// local process can read or write the raw partition.
	if err := l.waitUnixSocketListen(socket); err != nil {
		return appendPhysicalDiskLog(err, logFile, "qemu-nbd")
	}
	chownCmd := fmt.Sprintf("sudo chown %d:%d %s && sudo chmod 0600 %s",
		os.Getuid(), os.Getgid(), shellQuote(socket), shellQuote(socket))
	if err := l.host.RunInteractive("sh", "-c", chownCmd); err != nil {
		return err
	}

	// Record the qemu-nbd pid in the global reservation for liveness checks.
	if b, err := os.ReadFile(pidFile); err == nil {
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil {
			_ = updatePhysicalDiskReservationPID(disk, pid)
		}
	}
	return nil
}

func (l *limaVM) startPhysicalDiskNBDTunnel(disk physicalDiskRuntime) error {
	// Forward the guest NBD port to the host unix socket. OpenSSH supports
	// "-R port:local_socket", which avoids exposing the raw partition on a TCP
	// port accessible to every local process.
	target := fmt.Sprintf("%d:%s", disk.nbdGuestPort, disk.nbdSocketPath())
	if err := l.startSSHForward(disk.nbdTunnelPidFile(), disk.nbdTunnelLogFile(), "-R", target); err != nil {
		return err
	}
	if err := l.waitHostPID(disk.nbdTunnelPidFile()); err != nil {
		return appendPhysicalDiskLog(err, disk.nbdTunnelLogFile(), "NBD SSH tunnel")
	}
	return nil
}

func (l *limaVM) attachPhysicalDiskInGuest(disk physicalDiskRuntime, guestDevice string) error {
	writable := "false"
	if disk.Writable {
		writable = "true"
	}
	return l.runGuestWith(strings.NewReader(physicalDiskScript),
		"sudo", "sh", "-s", "--",
		disk.Name,
		disk.Backend,
		guestDevice,
		fmt.Sprint(disk.nbdGuestPort),
		disk.MountPoint,
		disk.FSType,
		writable,
		fmt.Sprint(disk.HostAccess.Enabled),
		disk.FSUUID,
	)
}

func (l *limaVM) startPhysicalDiskNFSTunnel(disk physicalDiskRuntime) error {
	if err := os.MkdirAll(disk.stateDir, 0755); err != nil {
		return err
	}
	port, err := freeTCPPort()
	if err != nil {
		return err
	}
	disk.nfsHostPort = port
	if err := os.WriteFile(disk.nfsHostPortFile(), []byte(fmt.Sprint(port)), 0644); err != nil {
		return err
	}

	target := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", port, physicalDiskNFSPort)
	if err := l.startSSHForward(disk.nfsTunnelPidFile(), disk.nfsTunnelLogFile(), "-L", target); err != nil {
		return err
	}
	if err := l.waitHostPID(disk.nfsTunnelPidFile()); err != nil {
		return appendPhysicalDiskLog(err, disk.nfsTunnelLogFile(), "NFS SSH tunnel")
	}
	if err := l.waitTCPListen(port); err != nil {
		return appendPhysicalDiskLog(err, disk.nfsTunnelLogFile(), "NFS SSH tunnel")
	}
	return nil
}

func (l *limaVM) mountPhysicalDiskOnHost(disk physicalDiskRuntime) error {
	port, err := readPort(disk.nfsHostPortFile())
	if err != nil {
		return err
	}
	disk.nfsHostPort = port

	if err := os.MkdirAll(disk.HostAccess.MountPoint, 0755); err != nil {
		if err := l.host.RunInteractive("sudo", "mkdir", "-p", disk.HostAccess.MountPoint); err != nil {
			return err
		}
	}
	if hostMountpointMounted(l, disk.HostAccess.MountPoint) {
		return fmt.Errorf("hostAccess.mountPoint %s is already mounted; unmount it or choose a different mountPoint", disk.HostAccess.MountPoint)
	}

	sourcePath, err := disk.nfsSourcePath()
	if err != nil {
		return err
	}

	// nosuid,nodev prevent setuid binaries or device nodes on the shared
	// filesystem from being executed or used as devices on macOS.
	opts := fmt.Sprintf("vers=4,tcp,nocallback,sec=sys,resvport,port=%d,nosuid,nodev", disk.nfsHostPort)
	source := "localhost:" + sourcePath
	var lastErr error
	for i := 0; i < 10; i++ {
		if lastErr = l.host.RunInteractive("sudo", "mount", "-t", "nfs", "-o", opts, source, disk.HostAccess.MountPoint); lastErr == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return lastErr
}

func (l *limaVM) unmountPhysicalDiskOnHost(disk physicalDiskRuntime) error {
	if !hostMountpointMounted(l, disk.HostAccess.MountPoint) {
		return nil
	}
	err := l.host.RunQuiet("sudo", "-n", "umount", disk.HostAccess.MountPoint)
	if err != nil {
		err = l.host.RunInteractive("sudo", "umount", disk.HostAccess.MountPoint)
	}
	if err != nil {
		return err
	}
	l.removeHostMountPointDir(disk)
	return nil
}

// removeHostMountPointDir removes the (now empty) host mount point directory on
// a best-effort basis.
func (l *limaVM) removeHostMountPointDir(disk physicalDiskRuntime) {
	mp := shellQuote(disk.HostAccess.MountPoint)
	_ = l.host.RunQuiet("sh", "-c", "rmdir "+mp+" 2>/dev/null || sudo -n rmdir "+mp+" 2>/dev/null || true")
}

func (l *limaVM) detachPhysicalDiskInGuest(disk physicalDiskRuntime) error {
	return l.runGuestQuiet("sudo", "sh", "-c", physicalDiskDetachScript(disk))
}

// physicalDiskDetachScript builds the in-guest script that unexports and
// unmounts a physical disk. The NBD device is only disconnected after the
// filesystem has been unmounted (or was never mounted), so a busy mount is
// never yanked out from under a live writable filesystem; a graceful VM shutdown
// will flush and unmount it otherwise.
func physicalDiskDetachScript(disk physicalDiskRuntime) string {
	lines := []string{
		`set -eu`,
		fmt.Sprintf("export_file=%s", shellQuote(filepath.Join("/etc/exports.d", "colima-physical-"+disk.Name+".exports"))),
		fmt.Sprintf("export_root_file=%s", shellQuote(filepath.Join("/etc/exports.d", "colima-physical-_root.exports"))),
		fmt.Sprintf("mount_point=%s", shellQuote(disk.MountPoint)),
		`rm -f "$export_file"`,
		`if ! find /etc/exports.d -name 'colima-physical-*.exports' ! -name 'colima-physical-_root.exports' | grep -q .; then rm -f "$export_root_file"; fi`,
		`exportfs -ra >/dev/null 2>&1 || true`,
		`umounted=0`,
		`if findmnt --noheadings --mountpoint "$mount_point" >/dev/null 2>&1; then`,
		`  i=0`,
		`  while [ $i -lt 5 ]; do`,
		`    if umount "$mount_point" 2>/dev/null; then umounted=1; break; fi`,
		`    i=$((i + 1))`,
		`    sleep 1`,
		`  done`,
		`  if [ "$umounted" != 1 ]; then echo "warning: unable to unmount $mount_point; leaving it to the VM shutdown" >&2; fi`,
		`fi`,
	}
	if disk.Backend == "nbd" {
		lines = append(lines,
			fmt.Sprintf("nbd_device=%s", shellQuote(disk.nbdDevice)),
			`if [ "$umounted" = 1 ] || ! findmnt --noheadings --mountpoint "$mount_point" >/dev/null 2>&1; then`,
			`  if command -v nbd-client >/dev/null 2>&1 && nbd-client -c "$nbd_device" >/dev/null 2>&1; then nbd-client -d "$nbd_device" >/dev/null 2>&1 || true; fi`,
			`fi`,
		)
	}
	return strings.Join(lines, "\n")
}

func hostMountpointMounted(l *limaVM, mountPoint string) bool {
	cmd := "mount | grep -F " + shellQuote(" on "+mountPoint+" ") + " >/dev/null"
	return l.host.RunQuiet("sh", "-c", cmd) == nil
}

func (l *limaVM) assertPhysicalDiskBackendLive(disk physicalDiskRuntime) error {
	if disk.Backend == "vz" {
		script := fmt.Sprintf("test -b %s && findmnt --noheadings --mountpoint %s >/dev/null", shellQuote(disk.guestDevice), shellQuote(disk.MountPoint))
		return l.runGuestQuiet("sh", "-c", script)
	}

	if err := l.waitPIDExists(disk.qemuPidFile()); err != nil {
		return appendPhysicalDiskLog(err, disk.qemuLogFile(), "qemu-nbd")
	}
	if err := l.waitHostPID(disk.nbdTunnelPidFile()); err != nil {
		return appendPhysicalDiskLog(err, disk.nbdTunnelLogFile(), "NBD SSH tunnel")
	}
	if err := l.waitUnixSocketListen(disk.nbdSocketPath()); err != nil {
		return appendPhysicalDiskLog(err, disk.qemuLogFile(), "qemu-nbd")
	}
	return nil
}

func (l *limaVM) assertPhysicalDiskHostAccessLive(disk physicalDiskRuntime) error {
	if err := l.waitHostPID(disk.nfsTunnelPidFile()); err != nil {
		return appendPhysicalDiskLog(err, disk.nfsTunnelLogFile(), "NFS SSH tunnel")
	}
	port, err := readPort(disk.nfsHostPortFile())
	if err != nil {
		return err
	}
	if err := l.waitTCPListen(port); err != nil {
		return appendPhysicalDiskLog(err, disk.nfsTunnelLogFile(), "NFS SSH tunnel")
	}
	if !hostMountpointMounted(l, disk.HostAccess.MountPoint) {
		return fmt.Errorf("%s is not mounted on host", disk.HostAccess.MountPoint)
	}
	return nil
}

func (l *limaVM) startSSHForward(pidFile, logFile string, forwardArgs ...string) error {
	if err := os.MkdirAll(filepath.Dir(pidFile), 0755); err != nil {
		return err
	}
	_ = os.Remove(pidFile)
	_ = os.Remove(logFile)
	sshConfig := filepath.Join(config.CurrentProfile().LimaInstanceDir(), "ssh.config")
	target := "lima-" + config.CurrentProfile().ID
	forwardTarget := ""
	if len(forwardArgs) > 0 {
		forwardTarget = forwardArgs[len(forwardArgs)-1]
	}
	args := []string{
		"ssh",
		"-F", sshConfig,
		"-o", "ControlMaster=no",
		"-o", "ControlPath=none",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
		"-f",
		"-N",
	}
	args = append(args, forwardArgs...)
	args = append(args, target)

	cmd := strings.Join([]string{
		shellJoin(args) + " >" + shellQuote(logFile) + " 2>&1",
		sshForwardPIDScanCommand(forwardTarget, target, pidFile),
		"test -s " + shellQuote(pidFile),
	}, "\n")
	return l.host.RunQuiet("sh", "-c", cmd)
}

// sshForwardPIDScanCommand returns the shell pipeline that records the PID of
// the ssh forward process we started. The instance target must match the final
// argument exactly so "lima-colima" does not also match "lima-colima-foo".
func sshForwardPIDScanCommand(forwardTarget, target, pidFile string) string {
	return "ps axww -o pid= -o command= | awk -v fwd=" + shellQuote(forwardTarget) +
		" -v target=" + shellQuote(target) + " " +
		`'{ pid=$1; $1=""; sub(/^ +/, ""); if ($0 ~ /^([^ ]*\/)?ssh[[:space:]]/ && index($0, fwd) && $NF == target) {print pid; exit} }' > ` +
		shellQuote(pidFile)
}

func (l *limaVM) waitHostPID(pidFile string) error {
	cmd := "test -s " + shellQuote(pidFile) + " && kill -0 $(cat " + shellQuote(pidFile) + ")"
	var err error
	for i := 0; i < 20; i++ {
		if err = l.host.RunQuiet("sh", "-c", cmd); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

func (l *limaVM) waitPIDExists(pidFile string) error {
	cmd := "test -s " + shellQuote(pidFile) + " && ps -p $(cat " + shellQuote(pidFile) + ") >/dev/null"
	var err error
	for i := 0; i < 20; i++ {
		if err = l.host.RunQuiet("sh", "-c", cmd); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// killHostPIDVerified stops the process recorded in pidFile only after
// confirming its command line still matches an SSH forward we started (the
// command must contain "ssh", every mustContain substring, and end with
// lastField). This prevents killing an unrelated process that reused a stale
// pid after a reboot.
func (l *limaVM) killHostPIDVerified(pidFile string, mustContain []string, lastField string) error {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return nil
	}
	_ = os.Remove(pidFile)
	pid := strings.TrimSpace(string(b))
	if pid == "" {
		return nil
	}
	cmd, err := l.host.RunOutput("ps", "-o", "command=", "-p", pid)
	if err != nil {
		return nil
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return nil
	}
	if !strings.Contains(cmd, "ssh") {
		logrus.Warnf("physical disk: pid file %s does not point to an ssh process; skipping kill", pidFile)
		return nil
	}
	for _, m := range mustContain {
		if !strings.Contains(cmd, m) {
			logrus.Warnf("physical disk: pid file %s command does not match expected forward %q; skipping kill", pidFile, m)
			return nil
		}
	}
	if lastField != "" && fields[len(fields)-1] != lastField {
		logrus.Warnf("physical disk: pid file %s command target %q does not match %q; skipping kill", pidFile, fields[len(fields)-1], lastField)
		return nil
	}
	return l.host.RunQuiet("kill", pid)
}

func (l *limaVM) killNFSForward(disk physicalDiskRuntime) error {
	mustContain := []string{"ssh"}
	if port, err := readPort(disk.nfsHostPortFile()); err == nil {
		mustContain = append(mustContain, fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", port, physicalDiskNFSPort))
	}
	return l.killHostPIDVerified(disk.nfsTunnelPidFile(), mustContain, disk.sshTarget())
}

func (l *limaVM) killNBDForward(disk physicalDiskRuntime) error {
	mustContain := []string{"ssh", fmt.Sprintf("%d:%s", disk.nbdGuestPort, disk.nbdSocketPath())}
	return l.killHostPIDVerified(disk.nbdTunnelPidFile(), mustContain, disk.sshTarget())
}

func (l *limaVM) killPhysicalDiskNBD(disk physicalDiskRuntime) error {
	// Stop qemu-nbd only after confirming the pid still refers to a qemu-nbd
	// serving this exact raw device. The pid file lives in a root-owned
	// directory, so it cannot be replaced by unprivileged code.
	pid := ""
	if b, err := os.ReadFile(disk.qemuPidFile()); err == nil {
		pid = strings.TrimSpace(string(b))
	}
	if pid != "" && l.physicalDiskQNBDRunningPID(pid, disk.RawDevice) {
		if err := l.host.RunInteractive("sudo", "kill", pid); err != nil {
			return err
		}
		// Wait for the process to exit before removing the runtime directory,
		// so a surviving qemu-nbd is reported instead of silently orphaned.
		for i := 0; i < 20 && l.physicalDiskQNBDRunningPID(pid, disk.RawDevice); i++ {
			time.Sleep(250 * time.Millisecond)
		}
		if l.physicalDiskQNBDRunningPID(pid, disk.RawDevice) {
			return fmt.Errorf("qemu-nbd for %s is still running", disk.RawDevice)
		}
	}
	// Remove the root-owned runtime directory (pid file and unix socket).
	if err := l.host.RunQuiet("sudo", "-n", "rm", "-rf", disk.hostStateDir()); err != nil {
		if err := l.host.RunInteractive("sudo", "rm", "-rf", disk.hostStateDir()); err != nil {
			return err
		}
	}
	return nil
}

func (l *limaVM) runGuestQuiet(args ...string) error {
	args = append([]string{limactl, "shell", "--workdir", "/", config.CurrentProfile().ID}, args...)
	return l.host.RunQuiet(args...)
}

func (l *limaVM) runGuestWith(stdin io.Reader, args ...string) error {
	args = append([]string{limactl, "shell", "--workdir", "/", config.CurrentProfile().ID}, args...)
	return l.host.RunWith(stdin, nil, args...)
}

func freeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()

	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected tcp listener address: %s", ln.Addr())
	}
	return addr.Port, nil
}

func readPort(file string) (int, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	var port int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &port); err != nil {
		return 0, err
	}
	return port, nil
}

func (p physicalDiskRuntime) nfsSourcePath() (string, error) {
	return physicalDiskNFSSourcePath(p.MountPoint)
}

func physicalDiskNFSSourcePath(mountPoint string) (string, error) {
	rel, err := filepath.Rel(physicalDiskNFSRoot, mountPoint)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("NFS host access requires mountPoint under %s", physicalDiskNFSRoot)
	}
	return "/" + filepath.ToSlash(rel), nil
}

func (l *limaVM) waitTCPListen(port int) error {
	var err error
	for i := 0; i < 40; i++ {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil
		}
		err = dialErr
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// waitUnixSocketListen waits until a unix socket accepts connections.
func (l *limaVM) waitUnixSocketListen(socket string) error {
	var err error
	for i := 0; i < 40; i++ {
		conn, dialErr := net.DialTimeout("unix", socket, 200*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil
		}
		err = dialErr
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// physicalDiskQNBDRunningPID reports whether pid is a qemu-nbd process whose
// final argument is rawDevice.
func (l *limaVM) physicalDiskQNBDRunningPID(pid, rawDevice string) bool {
	cmd, err := l.host.RunOutput("ps", "-o", "command=", "-p", pid)
	if err != nil {
		return false
	}
	fields := strings.Fields(cmd)
	return len(fields) > 0 && fields[len(fields)-1] == rawDevice && strings.Contains(cmd, "qemu-nbd")
}

// physicalDiskQNBDExists reports whether any qemu-nbd process is serving
// rawDevice (matched on the final argument).
func (l *limaVM) physicalDiskQNBDExists(rawDevice string) bool {
	out, err := l.host.RunOutput("ps", "axww", "-o", "command=")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[len(fields)-1] == rawDevice && strings.Contains(line, "qemu-nbd") {
			return true
		}
	}
	return false
}

func appendPhysicalDiskLog(err error, logFile, name string) error {
	b, readErr := os.ReadFile(logFile)
	if readErr != nil {
		return err
	}

	log := strings.TrimSpace(string(b))
	if log == "" {
		return err
	}
	const maxLogLen = 4096
	if len(log) > maxLogLen {
		log = log[:maxLogLen] + "\n..."
	}
	return fmt.Errorf("%w: %s log:\n%s", err, name, log)
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	return strings.Join(quoted, " ")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// hostStateDir returns the root-owned, reboot-cleared directory that holds the
// qemu-nbd pid file and unix socket for this disk. It is keyed by a hash of
// the profile and disk name because macOS limits unix socket paths (sun_path)
// to 104 bytes while profile and disk names are unbounded.
func (p physicalDiskRuntime) hostStateDir() string {
	sum := sha256.Sum256([]byte(config.CurrentProfile().ID + "|" + p.Name))
	return filepath.Join(physicalDiskHostRunDir, fmt.Sprintf("colima-pd-%x", sum[:8]))
}

// sshTarget returns the ssh config host alias used for this profile's instance.
func (p physicalDiskRuntime) sshTarget() string {
	return "lima-" + config.CurrentProfile().ID
}

func (p physicalDiskRuntime) qemuPidFile() string {
	return filepath.Join(p.hostStateDir(), "qemu-nbd.pid")
}
func (p physicalDiskRuntime) qemuLogFile() string { return filepath.Join(p.stateDir, "qemu-nbd.log") }
func (p physicalDiskRuntime) nbdSocketPath() string {
	return filepath.Join(p.hostStateDir(), "nbd.sock")
}
func (p physicalDiskRuntime) nbdTunnelPidFile() string {
	return filepath.Join(p.stateDir, "nbd-ssh.pid")
}
func (p physicalDiskRuntime) nbdTunnelLogFile() string {
	return filepath.Join(p.stateDir, "nbd-ssh.log")
}
func (p physicalDiskRuntime) nfsTunnelPidFile() string {
	return filepath.Join(p.stateDir, "nfs-ssh.pid")
}
func (p physicalDiskRuntime) nfsTunnelLogFile() string {
	return filepath.Join(p.stateDir, "nfs-ssh.log")
}
func (p physicalDiskRuntime) nfsHostPortFile() string {
	return filepath.Join(p.stateDir, "nfs-host.port")
}

// physicalDiskReservation records which Colima profile currently owns a host
// block device, so two profiles cannot attach the same partition at once.
type physicalDiskReservation struct {
	Profile string `json:"profile"`
	Backend string `json:"backend"`
	PID     int    `json:"pid"`
}

func physicalDiskReservationPath(disk physicalDiskRuntime) string {
	return filepath.Join(config.LocksDir(), "physical-disks", physicalDiskGuestBlockDeviceID(disk.Device)+".lock")
}

func readPhysicalDiskReservation(path string) (physicalDiskReservation, error) {
	var res physicalDiskReservation
	b, err := os.ReadFile(path)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return res, err
	}
	return res, nil
}

// acquirePhysicalDiskReservation reserves the device for the current profile.
// It fails if another profile holds a live reservation for the same device.
func (l *limaVM) acquirePhysicalDiskReservation(disk physicalDiskRuntime) error {
	path := physicalDiskReservationPath(disk)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err == nil {
			res := physicalDiskReservation{Profile: config.CurrentProfile().ID, Backend: disk.Backend}
			b, err := json.Marshal(res)
			if err != nil {
				_ = f.Close()
				return err
			}
			_, err = f.Write(append(b, '\n'))
			_ = f.Close()
			if err != nil {
				_ = os.Remove(path)
				return err
			}
			return nil
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		// The device is reserved; reclaim it if it is stale or ours.
		res, rerr := readPhysicalDiskReservation(path)
		if rerr != nil {
			_ = os.Remove(path)
			continue
		}
		if res.Profile == config.CurrentProfile().ID || !l.physicalDiskReservationAlive(disk, res) {
			_ = os.Remove(path)
			continue
		}
		return fmt.Errorf("device %s is already in use by colima profile %q (backend %s); stop that profile or use a different device", disk.Device, res.Profile, res.Backend)
	}
	return fmt.Errorf("failed to reserve device %s", disk.Device)
}

func releasePhysicalDiskReservation(disk physicalDiskRuntime) error {
	path := physicalDiskReservationPath(disk)
	res, err := readPhysicalDiskReservation(path)
	if err != nil {
		return nil
	}
	if res.Profile != config.CurrentProfile().ID {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func updatePhysicalDiskReservationPID(disk physicalDiskRuntime, pid int) error {
	path := physicalDiskReservationPath(disk)
	res, err := readPhysicalDiskReservation(path)
	if err != nil || res.Profile != config.CurrentProfile().ID {
		return err
	}
	res.PID = pid
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0644)
}

// assertPhysicalDiskReservationAvailable reports whether the device can be
// reserved by the current profile (read-only check, used before startup).
func (l *limaVM) assertPhysicalDiskReservationAvailable(disk physicalDiskRuntime) error {
	res, err := readPhysicalDiskReservation(physicalDiskReservationPath(disk))
	if err != nil {
		return nil
	}
	if res.Profile == config.CurrentProfile().ID {
		return nil
	}
	if l.physicalDiskReservationAlive(disk, res) {
		return fmt.Errorf("device %s is already in use by colima profile %q (backend %s); stop that profile or use a different device", disk.Device, res.Profile, res.Backend)
	}
	return nil
}

// physicalDiskReservationAlive reports whether the reservation is held by a
// live process or running instance other than a stale leftover.
func (l *limaVM) physicalDiskReservationAlive(disk physicalDiskRuntime, res physicalDiskReservation) bool {
	if res.Backend == "nbd" {
		if res.PID > 0 {
			return l.physicalDiskQNBDRunningPID(strconv.Itoa(res.PID), disk.RawDevice)
		}
		// Provisional reservation (qemu-nbd not started yet): look for a
		// qemu-nbd already serving this device.
		return l.physicalDiskQNBDExists(disk.RawDevice)
	}
	// vz: the owning profile's Lima instance must be running.
	instances, err := limautil.Instances(res.Profile)
	if err != nil {
		return false
	}
	for _, instance := range instances {
		if instance.Running() {
			return true
		}
	}
	return false
}
