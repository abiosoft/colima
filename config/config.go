package config

import (
	"fmt"
	"net"

	"github.com/abiosoft/colima/util"
	"github.com/abiosoft/colima/util/osutil"
)

const (
	AppName    = "colima"
	envProfile = "COLIMA_PROFILE" // environment variable for profile name
)

// VersionInfo is the application version info.
type VersionInfo struct {
	Version  string
	Revision string
}

func AppVersion() VersionInfo { return VersionInfo{Version: appVersion, Revision: revision} }
func EnvProfile() string      { return osutil.EnvVar(envProfile).Val() }

var (
	appVersion = "development"
	revision   = "unknown"
)

// Config is the application config.
type Config struct {
	CPU      int               `yaml:"cpu,omitempty"`
	Disk     int               `yaml:"disk,omitempty"`
	RootDisk int               `yaml:"rootDisk,omitempty"`
	Memory   float32           `yaml:"memory,omitempty"`
	Arch     string            `yaml:"arch,omitempty"`
	CPUType  string            `yaml:"cpuType,omitempty"`
	Network  Network           `yaml:"network,omitempty"`
	Env      map[string]string `yaml:"env,omitempty"` // environment variables
	Hostname string            `yaml:"hostname"`

	// SSH
	SSHPort      int  `yaml:"sshPort,omitempty"`
	ForwardAgent bool `yaml:"forwardAgent,omitempty"`
	SSHConfig    bool `yaml:"sshConfig,omitempty"` // config generation

	// VM
	VMType               string `yaml:"vmType,omitempty"`
	VZRosetta            bool   `yaml:"rosetta,omitempty"`
	Binfmt               *bool  `yaml:"binfmt,omitempty"`
	NestedVirtualization bool   `yaml:"nestedVirtualization,omitempty"`
	DiskImage            string `yaml:"diskImage,omitempty"`
	DiskImageMirror      string `yaml:"diskImageMirror,omitempty"`
	ForceDiskImage       *bool  `yaml:"forceDiskImage,omitempty"`
	PortForwarder        string `yaml:"portForwarder,omitempty"` // "ssh", "grpc"

	// volume mounts
	Mounts       []Mount `yaml:"mounts,omitempty"`
	MountType    string  `yaml:"mountType,omitempty"`
	MountINotify bool    `yaml:"mountInotify,omitempty"`

	// physical block devices mounted inside the VM.
	PhysicalDisks []PhysicalDisk `yaml:"physicalDisks,omitempty"`

	// Runtime is one of docker, containerd.
	Runtime         string `yaml:"runtime,omitempty"`
	ActivateRuntime *bool  `yaml:"autoActivate,omitempty"`

	// ModelRunner is the AI model runner (docker, ramalama).
	ModelRunner string `yaml:"modelRunner,omitempty"`

	// Kubernetes configuration
	Kubernetes Kubernetes `yaml:"kubernetes,omitempty"`

	// Docker configuration
	Docker map[string]any `yaml:"docker,omitempty"`

	// provision scripts
	Provision []Provision `yaml:"provision,omitempty"`
}

// Kubernetes is kubernetes configuration
type Kubernetes struct {
	Enabled bool     `yaml:"enabled"`
	Version string   `yaml:"version"`
	K3sArgs []string `yaml:"k3sArgs"`
	Port    int      `yaml:"port,omitempty"`
}

// Network is VM network configuration
type Network struct {
	Address         bool              `yaml:"address"`
	Subnet          string            `yaml:"subnet,omitempty"`
	NAT66Prefix     net.IP            `yaml:"nat66Prefix,omitempty"`
	DNSResolvers    []net.IP          `yaml:"dns"`
	DNSHosts        map[string]string `yaml:"dnsHosts"`
	HostAddresses   bool              `yaml:"hostAddresses"`
	Mode            string            `yaml:"mode"` // shared, bridged
	BridgeInterface string            `yaml:"interface"`
	PreferredRoute  bool              `yaml:"preferredRoute"`
	GatewayAddress  net.IP            `yaml:"gatewayAddress"`
}

// Mount is volume mount
type Mount struct {
	Location   string `yaml:"location"`
	MountPoint string `yaml:"mountPoint,omitempty"`
	Writable   bool   `yaml:"writable"`
}

// PhysicalDisk is a host block device exposed to the VM and mounted there.
type PhysicalDisk struct {
	Name       string                 `yaml:"name"`
	Device     string                 `yaml:"device"`
	RawDevice  string                 `yaml:"rawDevice,omitempty"`
	FSType     string                 `yaml:"fsType,omitempty"`
	FSUUID     string                 `yaml:"fsUUID,omitempty"`
	Writable   bool                   `yaml:"writable"`
	MountPoint string                 `yaml:"mountPoint,omitempty"`
	Backend    string                 `yaml:"backend,omitempty"`
	HostAccess PhysicalDiskHostAccess `yaml:"hostAccess,omitempty"`
}

// PhysicalDiskHostAccess exposes a VM-mounted physical disk back to the host.
type PhysicalDiskHostAccess struct {
	Enabled    bool   `yaml:"enabled"`
	Driver     string `yaml:"driver,omitempty"`
	MountPoint string `yaml:"mountPoint,omitempty"`
}

// Provision modes managed by Colima (not passed to Lima).
const (
	ProvisionModeAfterBoot = "after-boot"
	ProvisionModeReady     = "ready"
)

type Provision struct {
	Mode   string `yaml:"mode"`
	Script string `yaml:"script"`
}

// IsColimaMode returns true if the provision script is managed by Colima
// rather than being passed to Lima.
func (p Provision) IsColimaMode() bool {
	return p.Mode == ProvisionModeAfterBoot || p.Mode == ProvisionModeReady
}

func (c Config) MountsOrDefault() []Mount {
	// explicit empty list means mount home directory (matches yaml.go)
	if c.Mounts != nil && len(c.Mounts) == 0 {
		return []Mount{
			{Location: util.HomeDir(), Writable: true},
		}
	}

	// nil means no mounts, non-empty means user-specified mounts
	return c.Mounts
}

// AutoActivate returns if auto-activation of host client config is enabled.
func (c Config) AutoActivate() bool {
	if c.ActivateRuntime == nil {
		return true
	}
	return *c.ActivateRuntime
}

// Empty checks if the configuration is empty.
func (c Config) Empty() bool { return c.Runtime == "" } // this may be better but not really needed.

func (c Config) DriverLabel() string {
	if util.MacOS13OrNewer() && c.VMType == "vz" {
		return "macOS Virtualization.Framework"
	} else if util.MacOS13OrNewerOnArm() && c.VMType == "krunkit" {
		return "Krunkit"
	}
	return "QEMU"
}

// Disk is an instance disk size
type Disk int

// GiB returns the string represent of the disk in GiB.
func (d Disk) GiB() string { return fmt.Sprintf("%dGiB", d) }

// Int returns the disk size in bytes.
func (d Disk) Int() int64 { return 1024 * 1024 * 1024 * int64(d) }

// CtxKey returns the context key for config.
func CtxKey() any {
	return struct{ name string }{name: "colima_config"}
}
