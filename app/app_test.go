package app

import (
	"strconv"
	"testing"
)

func Test_sshConfigIncluded(t *testing.T) {
	t.Setenv("HOME", "/Users/me")

	const (
		home   = "/Users/me/.colima/ssh_config"
		volume = "/Volumes/Me's SSD/colima/ssh_config"
	)

	tests := []struct {
		name    string
		content string
		file    string
		want    bool
	}{
		{"empty", "", home, false},
		{"unquoted", "Include " + home, home, true},
		{"tilde", "Include ~/.colima/ssh_config", home, true},
		{"quoted", "Include " + strconv.Quote(home), home, true},
		{"after other lines", "# mine\n\nHost a\n  User b\n\nInclude " + home + "\n", home, true},
		{"trailing comment", "Include " + home + " # it's colima", home, true},
		{"commented out", "# Include " + home, home, false},
		{"no path", "Include # " + home, home, false},
		{"other file", "Include ~/.ssh/work", home, false},
		{"space and quote", "Include " + strconv.Quote(volume), volume, true},
		{"space and quote, unquoted", "Include " + volume, volume, false},
		{"below a broken line", "Include " + volume + "\n\nInclude " + strconv.Quote(volume), volume, true},
		{"double quote", `Include "/Volumes/a \"b\"/ssh_config"`, `/Volumes/a "b"/ssh_config`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sshConfigIncluded([]byte(tt.content), tt.file); got != tt.want {
				t.Errorf("sshConfigIncluded(%q, %q) = %v, want %v", tt.content, tt.file, got, tt.want)
			}
		})
	}
}
