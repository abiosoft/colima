package limautil

import (
	"bytes"
	"net"
	"strings"
)

// network interface for shared network in the virtual machine.
const NetInterface = "col0"

// network metric for the route
const NetMetric uint32 = 300
const NetMetricPreferred uint32 = 100

// IPAddress returns the ip address for profile.
// It returns the PTP address if networking is enabled or falls back to 127.0.0.1.
// It is guaranteed to return a value.
//
// TODO: unnecessary round-trip is done to get instance details from Lima.
func IPAddress(profileID string) string {
	const fallback = "127.0.0.1"
	instance, err := getInstance(profileID)
	if err != nil {
		return fallback
	}

	if len(instance.Network) > 0 {
		for _, n := range instance.Network {
			if n.Interface == NetInterface {
				return getIPAddress(profileID, n.Interface)
			}
		}
	}

	return fallback
}

// ReachableIPAddress returns the address k3s should advertise for profile.
//
// Unlike IPAddress it does not hide a not-yet-ready network behind the
// 127.0.0.1 fallback: when a reachable network address is enabled in the
// config but the shared network interface has not appeared yet, it returns
// "" so callers waiting for the VM IP keep retrying instead of installing
// k3s bound to eth0 with no advertise address. When no reachable address
// is configured, 127.0.0.1 remains the correct result.
func ReachableIPAddress(profileID string) string {
	instance, err := getInstance(profileID)
	if err != nil {
		return ""
	}

	hasInterface := false
	for _, n := range instance.Network {
		if n.Interface == NetInterface {
			hasInterface = true
			break
		}
	}

	networkAddress := false
	if conf, err := instance.Config(); err == nil {
		networkAddress = conf.Network.Address
	}

	return resolveReachableIPAddress(hasInterface, networkAddress, func() string {
		return getIPAddress(profileID, NetInterface)
	})
}

func resolveReachableIPAddress(hasInterface, networkAddressEnabled bool, lookup func() string) string {
	if hasInterface {
		return lookup()
	}
	if networkAddressEnabled {
		return ""
	}
	return "127.0.0.1"
}

// InternalIPAddress returns the internal IP address for the profile.
func InternalIPAddress(profileID string) string {
	return getIPAddress(profileID, "eth0")
}

func getIPAddress(profileID, interfaceName string) string {
	var buf bytes.Buffer
	// TODO: this should be less hacky
	cmd := Limactl("shell", profileID, "sh", "-c",
		`ip -4 addr show `+interfaceName+` | grep inet | awk -F' ' '{print $2 }' | cut -d/ -f1`)
	cmd.Stderr = nil
	cmd.Stdout = &buf

	_ = cmd.Run()
	return strings.TrimSpace(buf.String())
}

type LimaNetworkConfig struct {
	Mode    string `yaml:"mode"`
	Gateway net.IP `yaml:"gateway"`
	Netmask string `yaml:"netmask"`
}

type LimaNetwork struct {
	Networks struct {
		UserV2 LimaNetworkConfig `yaml:"user-v2"`
	} `yaml:"networks"`
}
