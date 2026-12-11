package limautil

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"github.com/abiosoft/colima/cli"
	"github.com/abiosoft/colima/config"
)

// EnvLimaHome is the environment variable for the Lima directory.
const EnvLimaHome = "LIMA_HOME"

// EnvLimaDrivers is the environment variable for the path to external Lima drivers.
const EnvLimaDrivers = "LIMA_DRIVERS_PATH"

// LimactlCommand is the limactl command.
const LimactlCommand = "limactl"

// Limactl prepares a limactl command.
func Limactl(args ...string) *exec.Cmd {
	cmd := cli.Command(LimactlCommand, args...)
	cmd.Env = append(cmd.Env, os.Environ()...)
	cmd.Env = append(cmd.Env, EnvLimaHome+"="+config.LimaDir())
	return cmd
}

// AssertACDriver checks that Apple's container CLI is available and that Lima has the
// ac driver (lima-driver-ac).
func AssertACDriver() error {
	if _, err := exec.LookPath("container"); err != nil {
		return fmt.Errorf("container not found in $PATH\nInstall from https://github.com/apple/container/releases")
	}
	var out, stderr bytes.Buffer
	cmd := Limactl("info")
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("error running 'limactl info': %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var info struct {
		VMTypes []string `json:"vmTypes"`
	}
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		return fmt.Errorf("error parsing 'limactl info': %w", err)
	}
	if !slices.Contains(info.VMTypes, "ac") {
		return fmt.Errorf("lima has no 'ac' driver\nInstall Lima 2.0 or newer and lima-driver-ac: https://github.com/soylent-io/lima-driver-ac")
	}
	return nil
}
