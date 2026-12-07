// Package autostart manages per-profile launchd LaunchAgents that start a
// Colima profile automatically at login (macOS only). It is the mechanism that
// keeps host-backed resources such as physicalDisks mounted as part of the
// normal Colima lifecycle, without a manual `colima start` after every login.
package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// labelPrefix prefixes the launchd service label for a profile.
const labelPrefix = "dev.colima.autostart."

// macOSSupported reports whether autostart (launchd) is available.
func macOSSupported() error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("autostart is only supported on macOS")
	}
	return nil
}

// Label returns the launchd service label for the profile.
func Label(profileShort string) string {
	return labelPrefix + sanitize(profileShort)
}

// PlistPath returns the LaunchAgent plist path for the profile.
func PlistPath(profileShort string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", Label(profileShort)+".plist"), nil
}

// GenPlist returns the LaunchAgent plist content that runs
// `executable -p profileShort start` at login.
func GenPlist(profileShort, executable, logPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>-p</string>
		<string>%s</string>
		<string>start</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>%s</string>
	</dict>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, xmlEscape(Label(profileShort)), xmlEscape(executable), xmlEscape(profileShort),
		xmlEscape(pathEnv()), xmlEscape(logPath), xmlEscape(logPath))
}

// pathEnv returns a PATH for the LaunchAgent that includes the locations
// Colima relies on (Homebrew, system dirs, and the user's bin dirs) so that
// lima/qemu and the container runtime are found when the agent runs.
func pathEnv() string {
	dirs := []string{
		"/opt/homebrew/bin", "/opt/homebrew/sbin",
		"/usr/local/bin", "/usr/local/sbin",
		"/usr/bin", "/bin", "/usr/sbin", "/sbin",
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "bin"), filepath.Join(home, ".local", "bin"))
	}
	return strings.Join(dirs, ":")
}

// Install writes the LaunchAgent plist and loads it with launchctl so the
// profile starts at login. It is idempotent (re-installing refreshes the agent).
func Install(profileShort, executable, logPath string) error {
	if err := macOSSupported(); err != nil {
		return err
	}
	plistPath, err := PlistPath(profileShort)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(plistPath, []byte(GenPlist(profileShort, executable, logPath)), 0644); err != nil {
		return err
	}
	// Replace any previously loaded agent, then load the new one.
	clearAgent(Label(profileShort))
	if err := launchctl("bootstrap", domain(), plistPath); err != nil {
		// A failed bootstrap can leave a broken registration behind that makes
		// retries fail; clear it so a subsequent install can succeed.
		clearAgent(Label(profileShort))
		return err
	}
	return nil
}

// Uninstall unloads the LaunchAgent and removes its plist. It is idempotent.
func Uninstall(profileShort string) error {
	if err := macOSSupported(); err != nil {
		return err
	}
	clearAgent(Label(profileShort))
	plistPath, err := PlistPath(profileShort)
	if err != nil {
		return err
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// clearAgent unloads a service from the user domain. bootout takes the
// domain-target as a single argument (gui/<uid>/<label>); a failed or broken
// registration can block a later bootstrap, so also issue the legacy remove.
// Both errors are ignored because the agent may not be loaded.
func clearAgent(label string) {
	_ = launchctl("bootout", domain()+"/"+label)
	_ = launchctl("remove", label)
}

// Status reports whether the LaunchAgent is currently loaded with launchd.
func Status(profileShort string) (bool, error) {
	if err := macOSSupported(); err != nil {
		return false, err
	}
	// launchctl print takes the domain-target as a single argument
	// (gui/<uid>/<label>); passing them separately prints the whole domain and
	// always succeeds.
	err := launchctl("print", domain()+"/"+Label(profileShort))
	return err == nil, nil
}

func domain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func launchctl(args ...string) error {
	cmd := exec.Command("launchctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// sanitize makes a profile name safe for a launchd label and plist filename.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}
