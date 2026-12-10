package configmanager

import (
	"net"
	"testing"

	"github.com/abiosoft/colima/config"
	"github.com/abiosoft/colima/environment"
)

func TestValidateMounts(t *testing.T) {
	tests := []struct {
		name    string
		mounts  []config.Mount
		wantErr bool
	}{
		{name: "empty", mounts: nil, wantErr: false},
		{name: "no spaces", mounts: []config.Mount{{Location: "/Users/me/data"}}, wantErr: false},
		{name: "space in location", mounts: []config.Mount{{Location: "/Volumes/External HD"}}, wantErr: true},
		{name: "space in mountPoint", mounts: []config.Mount{{Location: "/Volumes/ext", MountPoint: "/mnt/External HD"}}, wantErr: true},
		{name: "valid then invalid", mounts: []config.Mount{{Location: "/Users/me/ok"}, {Location: "/Volumes/bad dir"}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateMounts(tt.mounts); (err != nil) != tt.wantErr {
				t.Errorf("validateMounts() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateNetworkSubnet(t *testing.T) {
	tests := []struct {
		name    string
		config  config.Config
		wantErr bool
	}{
		{name: "unset"},
		{
			name: "QEMU shared",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.0/24"},
			},
		},
		{
			name: "Krunkit shared",
			config: config.Config{
				VMType:  "krunkit",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.0/24"},
			},
		},
		{
			name: "VZ shared",
			config: config.Config{
				VMType:  "vz",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.0/24"},
			},
			wantErr: true,
		},
		{
			name: "bridged",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "bridged", Subnet: "192.168.107.0/24"},
			},
			wantErr: true,
		},
		{
			name: "invalid subnet",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "invalid"},
			},
			wantErr: true,
		},
		{
			name: "missing prefix length",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.0"},
			},
			wantErr: true,
		},
		{
			name: "IPv6 subnet",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "fd00::/64"},
			},
			wantErr: true,
		},
		{
			name: "host address",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.10/24"},
			},
			wantErr: true,
		},
		{
			name: "not enough usable addresses",
			config: config.Config{
				VMType:  "qemu",
				Network: config.Network{Mode: "shared", Subnet: "192.168.107.0/31"},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateNetworkSubnet(tt.config); (err != nil) != tt.wantErr {
				t.Errorf("validateNetworkSubnet() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateAC(t *testing.T) {
	foreign := "aarch64"
	if environment.HostArch() == environment.AARCH64 {
		foreign = "x86_64"
	}
	tests := []struct {
		name    string
		config  config.Config
		wantErr bool
	}{
		{name: "docker", config: config.Config{Runtime: "docker", MountType: "virtiofs"}},
		{name: "none with sshfs", config: config.Config{Runtime: "none", MountType: "sshfs"}},
		{name: "oci disk image", config: config.Config{Runtime: "docker", DiskImage: "oci://example.com/img:1"}},
		{name: "containerd", config: config.Config{Runtime: "containerd"}, wantErr: true},
		{name: "incus", config: config.Config{Runtime: "incus"}, wantErr: true},
		{name: "kubernetes", config: config.Config{Runtime: "docker", Kubernetes: config.Kubernetes{Enabled: true}}, wantErr: true},
		{name: "9p", config: config.Config{Runtime: "docker", MountType: "9p"}, wantErr: true},
		{name: "network address", config: config.Config{Runtime: "docker", Network: config.Network{Address: true}}, wantErr: true},
		{name: "bridged", config: config.Config{Runtime: "docker", Network: config.Network{Mode: "bridged"}}, wantErr: true},
		{name: "host addresses", config: config.Config{Runtime: "docker", Network: config.Network{HostAddresses: true}}, wantErr: true},
		{name: "subnet", config: config.Config{Runtime: "docker", Network: config.Network{Subnet: "192.168.6.0/24"}}, wantErr: true},
		{name: "nat66 prefix", config: config.Config{Runtime: "docker", Network: config.Network{NAT66Prefix: net.ParseIP("fd00::")}}, wantErr: true},
		{name: "file disk image", config: config.Config{Runtime: "docker", DiskImage: "/tmp/disk.raw"}, wantErr: true},
		{name: "default dns hosts", config: config.Config{Runtime: "docker", Network: config.Network{DNSHosts: map[string]string{"host.docker.internal": "host.lima.internal"}}}},
		{name: "dns resolvers", config: config.Config{Runtime: "docker", Network: config.Network{DNSResolvers: []net.IP{net.ParseIP("1.1.1.1")}}}, wantErr: true},
		{name: "custom dns hosts", config: config.Config{Runtime: "docker", Network: config.Network{DNSHosts: map[string]string{"example.com": "1.2.3.4"}}}, wantErr: true},
		{name: "foreign arch", config: config.Config{Runtime: "docker", Arch: foreign}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateAC(tt.config); (err != nil) != tt.wantErr {
				t.Errorf("validateAC() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
