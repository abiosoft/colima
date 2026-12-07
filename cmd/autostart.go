package cmd

import (
	"fmt"
	"path/filepath"

	"github.com/abiosoft/colima/autostart"
	"github.com/abiosoft/colima/cmd/root"
	"github.com/abiosoft/colima/config"
	"github.com/abiosoft/colima/util/osutil"
	"github.com/spf13/cobra"
)

// autostartCmd represents the autostart command
var autostartCmd = &cobra.Command{
	Use:   "autostart",
	Short: "manage automatic start of the profile at login",
	Long: `Manage automatic start of the Colima profile at login (macOS).

This installs a launchd LaunchAgent that runs "colima -p <profile> start" at
login, so host-backed resources such as physicalDisks are mounted as part of
the normal Colima lifecycle without a manual start after every login.`,
}

var autostartEnableCmd = &cobra.Command{
	Use:   "enable",
	Short: "start the profile automatically at login",
	RunE: func(cmd *cobra.Command, args []string) error {
		profile := config.CurrentProfile()
		logPath := filepath.Join(profile.ConfigDir(), "autostart.log")
		if err := autostart.Install(profile.ShortName, osutil.Executable(), logPath); err != nil {
			return err
		}
		fmt.Printf("autostart enabled for %s (starts at login)\n", profile.DisplayName)
		return nil
	},
}

var autostartDisableCmd = &cobra.Command{
	Use:   "disable",
	Short: "stop starting the profile automatically at login",
	RunE: func(cmd *cobra.Command, args []string) error {
		profile := config.CurrentProfile()
		if err := autostart.Uninstall(profile.ShortName); err != nil {
			return err
		}
		fmt.Printf("autostart disabled for %s\n", profile.DisplayName)
		return nil
	},
}

var autostartStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "print whether the profile is set to start at login",
	RunE: func(cmd *cobra.Command, args []string) error {
		profile := config.CurrentProfile()
		loaded, err := autostart.Status(profile.ShortName)
		if err != nil {
			return err
		}
		if loaded {
			fmt.Printf("%s: autostart enabled (starts at login)\n", profile.DisplayName)
		} else {
			fmt.Printf("%s: autostart disabled\n", profile.DisplayName)
		}
		return nil
	},
}

func init() {
	root.Cmd().AddCommand(autostartCmd)
	autostartCmd.AddCommand(autostartEnableCmd, autostartDisableCmd, autostartStatusCmd)
}
