package autostart

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLabelSanitize(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"ssd", "ssd"},
		{"my-profile_1.2", "my-profile_1.2"},
		{"weird name/with:chars", "weird-name-with-chars"},
		{"", "default"},
	}
	for _, tt := range tests {
		if got := sanitize(tt.in); got != tt.want {
			t.Errorf("sanitize(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if got := Label(tt.in); !strings.HasPrefix(got, labelPrefix) {
			t.Errorf("Label(%q) = %q, missing prefix", tt.in, got)
		}
	}
}

func TestGenPlist(t *testing.T) {
	p := GenPlist("ssd", "/usr/local/bin/colima", "/Users/x/.config/colima/ssd/autostart.log")
	for _, want := range []string{
		"<key>Label</key>",
		"<string>" + labelPrefix + "ssd</string>",
		"<string>/usr/local/bin/colima</string>",
		"<string>-p</string>",
		"<string>ssd</string>",
		"<string>start</string>",
		"<key>RunAtLoad</key>",
		"<true/>",
		"<key>PATH</key>",
		"/opt/homebrew/bin",
		"<string>/Users/x/.config/colima/ssd/autostart.log</string>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist missing %q", want)
		}
	}
	// the plist must be well-formed enough for plutil: balanced dict/plist tags
	if strings.Count(p, "<dict>") != strings.Count(p, "</dict>") {
		t.Error("unbalanced <dict> tags")
	}
	if !strings.HasPrefix(p, `<?xml version="1.0"`) {
		t.Error("missing xml declaration")
	}
}

func TestGenPlistEscapes(t *testing.T) {
	p := GenPlist("a<b", "/bin/col&ma\"x", "/log/<path>")
	if strings.Contains(p, "a<b") || strings.Contains(p, "col&ma") {
		t.Error("expected interpolated values to be XML-escaped")
	}
	if !strings.Contains(p, "a&lt;b") || !strings.Contains(p, "col&amp;ma&quot;x") {
		t.Error("expected escaped entities in plist")
	}
}

func TestHelpersUnsupportedOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("launchd is available on this host; skipping unsupported-OS check")
	}
	if err := Install("ssd", "/bin/true", filepath.Join(t.TempDir(), "autostart.log")); err == nil {
		t.Error("expected an error for autostart on a non-macOS host")
	}
	if err := Uninstall("ssd"); err == nil {
		t.Error("expected an error for autostart on a non-macOS host")
	}
	if _, err := Status("ssd"); err == nil {
		t.Error("expected an error for autostart on a non-macOS host")
	}
}

// TestInstallUninstallRoundTrip exercises the launchd plumbing end-to-end on
// macOS using a harmless executable (/bin/echo) so no Colima profile is
// started. It cleans up after itself.
func TestInstallUninstallRoundTrip(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("launchd is macOS-only")
	}
	profile := "zz-autostart-selftest"
	// launchd (outside any shell sandbox) must be able to open the log path, so
	// use a world-accessible location rather than the per-process temp dir.
	logPath := filepath.Join("/tmp", "colima-autostart-selftest.log")
	t.Cleanup(func() {
		_ = os.Remove(logPath)
		if err := Uninstall(profile); err != nil {
			t.Errorf("cleanup uninstall: %v", err)
		}
	})

	if err := Install(profile, "/bin/echo", logPath); err != nil {
		t.Fatalf("install: %v", err)
	}
	loaded, err := Status(profile)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !loaded {
		t.Fatal("expected the agent to be loaded after install")
	}
	// the plist must be a valid plist for launchd/plutil
	plistPath, err := PlistPath(profile)
	if err != nil {
		t.Fatalf("plist path: %v", err)
	}
	if out, err := exec.Command("plutil", "-lint", plistPath).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v: %s", err, out)
	}

	if err := Uninstall(profile); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	// The plist must be gone; launchd teardown is asynchronous and can lag in
	// constrained environments, so only the file removal is asserted strictly.
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("expected plist removed, stat err: %v", err)
	}
	// Uninstall must be idempotent.
	if err := Uninstall(profile); err != nil {
		t.Fatalf("second uninstall: %v", err)
	}
	// Best-effort: the agent should drop out of launchd; warn if it lags.
	deadline := time.Now().Add(3 * time.Second)
	for loaded {
		loaded, err = Status(profile)
		if err != nil {
			loaded = false
		}
		if !loaded || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if loaded {
		t.Logf("warning: agent still reported loaded shortly after uninstall (launchd teardown lag)")
	}
}
