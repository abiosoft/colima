package configmanager

import (
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/abiosoft/colima/config"
	"github.com/abiosoft/colima/environment"
	"github.com/abiosoft/colima/util"
	"github.com/abiosoft/colima/util/yamlutil"
	"gopkg.in/yaml.v3"
)

// Save saves the config.
func Save(c config.Config) error {
	return yamlutil.Save(c, config.CurrentProfile().File())
}

// SaveFromFile loads configuration from file and save as config.
func SaveFromFile(file string) error {
	c, err := LoadFrom(file)
	if err != nil {
		return err
	}
	return Save(c)
}

// SaveToFile saves configuration to file.
func SaveToFile(c config.Config, file string) error {
	return yamlutil.Save(c, file)
}

// LoadFrom loads config from file.
func LoadFrom(file string) (config.Config, error) {
	var c config.Config
	b, err := os.ReadFile(file)
	if err != nil {
		return c, fmt.Errorf("could not load config from file: %w", err)
	}

	err = yaml.Unmarshal(b, &c)
	if err != nil {
		return c, fmt.Errorf("could not load config from file: %w", err)
	}

	return c, nil
}

// ValidateConfig validates config before we use it
func ValidateConfig(c config.Config) error {
	validMountTypes := map[string]bool{"9p": true, "sshfs": true}
	validPortForwarders := map[string]bool{"grpc": true, "ssh": true, "none": true}

	if util.MacOS13OrNewer() {
		validMountTypes["virtiofs"] = true
	}
	if _, ok := validMountTypes[c.MountType]; !ok {
		return fmt.Errorf("invalid mountType: '%s'", c.MountType)
	}
	validVMTypes := map[string]bool{"qemu": true}
	if util.MacOS13OrNewer() {
		validVMTypes["vz"] = true
	}
	if util.MacOS13OrNewerOnArm() {
		validVMTypes["krunkit"] = true
	}
	if util.MacOS26OrNewer() {
		validVMTypes["ac"] = true
	}
	if c.VMType == "krunkit" && !util.MacOS13OrNewerOnArm() {
		return fmt.Errorf("vmType 'krunkit' is only available on macOS with Apple Silicon")
	}
	if _, ok := validVMTypes[c.VMType]; !ok {
		return fmt.Errorf("invalid vmType: '%s'", c.VMType)
	}
	if c.VMType == "qemu" {
		if err := util.AssertQemuImg(); err != nil {
			return fmt.Errorf("cannot use vmType: '%s', error: %w", c.VMType, err)
		}
	}
	if c.VMType == "krunkit" {
		if err := util.AssertKrunkit(); err != nil {
			return fmt.Errorf("cannot use vmType: '%s', error: %w", c.VMType, err)
		}
	}
	if c.VMType == "ac" {
		if err := validateAC(c); err != nil {
			return fmt.Errorf("cannot use vmType: '%s', error: %w", c.VMType, err)
		}
	}

	if c.DiskImage != "" {
		if strings.HasPrefix(c.DiskImage, "http://") || strings.HasPrefix(c.DiskImage, "https://") {
			return fmt.Errorf("cannot use diskImage: remote URLs not supported, only local files can be specified")
		}
	}

	if _, ok := validPortForwarders[c.PortForwarder]; !ok {
		return fmt.Errorf("invalid port forwarder: '%s'", c.PortForwarder)
	}

	if c.Network.GatewayAddress != nil {
		if err := validateGatewayAddress(c.Network.GatewayAddress); err != nil {
			return err
		}
	}

	if err := validateNetworkSubnet(c); err != nil {
		return err
	}
	if err := validateNetworkNat66Prefix(c); err != nil {
		return err
	}

	if err := validateMounts(c.Mounts); err != nil {
		return err
	}

	return nil
}

// validateAC checks the settings vmType 'ac' (Apple container through lima-driver-ac)
// does not support.
func validateAC(c config.Config) error {
	if c.Arch != "" && environment.Arch(c.Arch).Value() != environment.HostArch() {
		return fmt.Errorf("arch %q: only the host architecture is supported", c.Arch)
	}
	if c.Runtime != "docker" && !environment.IsNoneRuntime(c.Runtime) {
		return fmt.Errorf("runtime %q: only 'docker' and 'none' are supported", c.Runtime)
	}
	if c.Kubernetes.Enabled {
		return fmt.Errorf("kubernetes is not supported")
	}
	if c.MountType == "9p" {
		return fmt.Errorf("mountType '9p' is not supported, use 'virtiofs' or 'sshfs'")
	}
	if c.Network.Address || c.Network.Mode == "bridged" {
		return fmt.Errorf("network address and bridged mode are not supported; the instance has its own address on container's network")
	}
	if c.Network.HostAddresses {
		return fmt.Errorf("network hostAddresses is not supported; host addresses would shadow container's network in the VM")
	}
	if c.Network.Subnet != "" || c.Network.NAT66Prefix != nil {
		return fmt.Errorf("network subnet and nat66Prefix are not supported; the instance is on container's network")
	}
	if c.DiskImage != "" && !strings.HasPrefix(c.DiskImage, "oci://") {
		return fmt.Errorf("diskImage must be an OCI image reference (oci://...)")
	}
	// the guest uses container's DNS server, not Lima's host resolver
	if len(c.Network.DNSResolvers) > 0 {
		return fmt.Errorf("custom DNS resolvers are not supported")
	}
	for host, target := range c.Network.DNSHosts {
		if host != "host.docker.internal" || target != "host.lima.internal" {
			return fmt.Errorf("dnsHosts are not supported")
		}
	}
	if c.DiskImageMirror != "" {
		return fmt.Errorf("diskImageMirror is not supported; container pulls the OCI image")
	}
	return nil
}

func validateNetworkSubnet(c config.Config) error {
	if c.Network.Subnet == "" {
		return nil
	}
	if _, err := config.ParseSubnet(c.Network.Subnet); err != nil {
		return err
	}
	if c.Network.Mode != "shared" {
		return fmt.Errorf("network subnet is only supported with shared network mode")
	}
	if c.VMType == "vz" {
		return fmt.Errorf("network subnet is not supported with vmType 'vz'")
	}
	return nil
}

func validateNetworkNat66Prefix(c config.Config) error {
	prefix := c.Network.NAT66Prefix
	if prefix == nil {
		return nil
	}
	ip6 := prefix.To16()
	if prefix.To4() != nil || ip6 == nil || ip6[0] != 0xfd || !ip6.Equal(ip6.Mask(net.CIDRMask(64, 128))) {
		return fmt.Errorf("network nat66Prefix %q must be an IPv6 ULA address with its lower 64 bits set to zero", prefix)
	}
	if c.Network.Mode != "shared" {
		return fmt.Errorf("network nat66Prefix is only supported with shared network mode")
	}
	if c.VMType == "vz" {
		return fmt.Errorf("network nat66Prefix is not supported with vmType 'vz'")
	}
	return nil
}

// Load loads the config.
// Error is only returned if the config file exists but could not be loaded.
// No error is returned if the config file does not exist.
func Load() (c config.Config, err error) {
	f := config.CurrentProfile().File()
	if _, err := os.Stat(f); err != nil {
		return c, nil
	}

	return LoadFrom(f)
}

// LoadInstance is like Load but returns the config of the currently running instance.
func LoadInstance() (config.Config, error) {
	return LoadFrom(config.CurrentProfile().StateFile())
}

// Teardown deletes the config.
func Teardown() error {
	dir := config.CurrentProfile().ConfigDir()
	if _, err := os.Stat(dir); err == nil {
		return os.RemoveAll(dir)
	}
	return nil
}

// Validates that gateway is a valid IPv4 address and that the last octet is “2”.
// Lima uses the last octet as 2 for gateways.
func validateGatewayAddress(gateway net.IP) error {
	ip4 := gateway.To4()
	if ip4 == nil {
		return fmt.Errorf("gateway %q is not IPv4", gateway)
	}

	// Check last octet
	if ip4[3] != 2 {
		return fmt.Errorf("the last octet of gateway %q is not 2", gateway)
	}

	return nil
}

// validateMounts ensures mount paths do not contain spaces, which are not
// supported by the underlying Lima runtime and otherwise fail silently.
// See https://github.com/abiosoft/colima/issues/1471.
func validateMounts(mounts []config.Mount) error {
	for _, m := range mounts {
		for _, p := range []string{m.Location, m.MountPoint} {
			if strings.Contains(p, " ") {
				return fmt.Errorf("mount path with spaces is not supported by the underlying Lima runtime: %q", p)
			}
		}
	}
	return nil
}
