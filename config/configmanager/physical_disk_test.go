package configmanager

import (
	"strings"
	"testing"

	"github.com/abiosoft/colima/config"
)

func TestValidatePhysicalDisks(t *testing.T) {
	// validatePhysicalDisks is platform-independent; the macOS-only restriction
	// is enforced by ValidateConfig, so these cases run on every platform.
	tests := []struct {
		name    string
		vmType  string
		disks   []config.PhysicalDisk
		wantErr string
	}{
		{
			name:   "valid writable nfs disk",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{
					Name:      "src",
					Device:    "/dev/disk0s6",
					RawDevice: "/dev/rdisk0s6",
					FSType:    "ext4",
					Writable:  true,
					HostAccess: config.PhysicalDiskHostAccess{
						Enabled:    true,
						Driver:     "nfs",
						MountPoint: "/Volumes/Colima/src",
					},
				},
			},
		},
		{
			name:   "whole disk rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0"},
			},
			wantErr: "must target a partition",
		},
		{
			name:   "unsupported filesystem",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", FSType: "apfs"},
			},
			wantErr: "fsType",
		},
		{
			name:   "valid vz backend",
			vmType: "vz",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", Backend: "vz"},
			},
		},
		{
			name:   "vz backend with empty vmType deferred to startup",
			vmType: "",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", Backend: "vz"},
			},
		},
		{
			name:   "vz backend requires vz vm",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", Backend: "vz"},
			},
			wantErr: "requires vmType: vz",
		},
		{
			name:   "duplicate host mountpoint",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "one", Device: "/dev/disk0s6", HostAccess: config.PhysicalDiskHostAccess{Enabled: true, MountPoint: "/Volumes/Colima/src"}},
				{Name: "two", Device: "/dev/disk0s7", HostAccess: config.PhysicalDiskHostAccess{Enabled: true, MountPoint: "/Volumes/Colima/src"}},
			},
			wantErr: "hostAccess.mountPoint",
		},
		{
			name:   "nested device path rejected",
			vmType: "vz",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0/disk0s6", Backend: "vz"},
			},
			wantErr: "device must be an absolute /dev/diskNsM path",
		},
		{
			name:   "non-dev rawDevice rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", RawDevice: "/tmp/rdisk0s6"},
			},
			wantErr: "rawDevice must be an absolute /dev/rdiskNsM path",
		},
		{
			name:   "mismatched rawDevice rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", RawDevice: "/dev/rdisk0s2"},
			},
			wantErr: "rawDevice \"/dev/rdisk0s2\" must match device \"/dev/disk0s6\"",
		},
		{
			name:   "guest mountPoint outside /mnt rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", MountPoint: "/etc/physical"},
			},
			wantErr: "must be under /mnt/",
		},
		{
			name:   "guest mountPoint not cleaned rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", MountPoint: "/mnt/../etc"},
			},
			wantErr: "cleaned absolute path",
		},
		{
			name:   "hostAccess mountPoint outside /Volumes rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", HostAccess: config.PhysicalDiskHostAccess{Enabled: true, MountPoint: "/Users/me/disk"}},
			},
			wantErr: "must be under /Volumes/",
		},
		{
			name:   "nested guest mountPoints rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "one", Device: "/dev/disk0s6", MountPoint: "/mnt/data"},
				{Name: "two", Device: "/dev/disk0s7", MountPoint: "/mnt/data/nested"},
			},
			wantErr: "conflicts with nested mountPoint",
		},
		{
			name:   "nested host mountPoints rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "one", Device: "/dev/disk0s6", HostAccess: config.PhysicalDiskHostAccess{Enabled: true, MountPoint: "/Volumes/Colima"}},
				{Name: "two", Device: "/dev/disk0s7", HostAccess: config.PhysicalDiskHostAccess{Enabled: true, MountPoint: "/Volumes/Colima/src"}},
			},
			wantErr: "conflicts with nested mountPoint",
		},
		{
			name:   "fsUUID accepted",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", FSUUID: "12345678-1234-1234-1234-123456789abc"},
			},
		},
		{
			name:   "invalid fsUUID rejected",
			vmType: "qemu",
			disks: []config.PhysicalDisk{
				{Name: "src", Device: "/dev/disk0s6", FSUUID: "not a uuid; rm -rf /"},
			},
			wantErr: "fsUUID",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePhysicalDisks(tt.disks, tt.vmType)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("validatePhysicalDisks() error = %v", err)
			}
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("validatePhysicalDisks() expected error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("validatePhysicalDisks() error = %v, want containing %q", err, tt.wantErr)
				}
			}
		})
	}
}
