package docker

import (
	"slices"
	"testing"
)

func TestDaemonConfExecOptsFromConfigFile(t *testing.T) {
	// YAML unmarshals the docker config into []any, not []string.
	conf := map[string]any{
		"exec-opts":      []any{"native.cgroupdriver=overlay2"},
		hostGatewayIPKey: "10.0.0.2",
	}
	out := daemonConf(conf)
	opts, ok := out["exec-opts"].([]string)
	if !ok {
		t.Fatalf("exec-opts type = %T, want []string", out["exec-opts"])
	}
	if !slices.Contains(opts, "native.cgroupdriver=cgroupfs") {
		t.Errorf("exec-opts = %v, want cgroupfs appended", opts)
	}
	if !slices.Contains(opts, "native.cgroupdriver=overlay2") {
		t.Errorf("exec-opts = %v, want user value kept", opts)
	}
	// daemon.json must not carry host-gateway-ip, but the caller's map
	// must keep it for getHostGatewayIp/addHostGateway.
	if _, ok := out[hostGatewayIPKey]; ok {
		t.Error("daemon config still contains host-gateway-ip")
	}
	if conf[hostGatewayIPKey] != "10.0.0.2" {
		t.Error("caller's config lost host-gateway-ip")
	}
}

func TestDaemonConfExecOptsNoDuplicate(t *testing.T) {
	conf := map[string]any{"exec-opts": []string{"native.cgroupdriver=cgroupfs"}}
	opts := daemonConf(conf)["exec-opts"].([]string)
	if len(opts) != 1 {
		t.Errorf("exec-opts = %v, want no duplicate cgroupfs", opts)
	}
}

func TestDaemonConfDefaults(t *testing.T) {
	out := daemonConf(nil)
	opts := out["exec-opts"].([]string)
	if !slices.Equal(opts, []string{"native.cgroupdriver=cgroupfs"}) {
		t.Errorf("exec-opts = %v, want cgroupfs default", opts)
	}
}

func TestGetHostGatewayIpUserOverride(t *testing.T) {
	// No guest: the override must be honoured without querying the VM.
	ip, err := getHostGatewayIp(dockerRuntime{}, map[string]any{hostGatewayIPKey: "10.0.0.2"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ip != "10.0.0.2" {
		t.Errorf("ip = %q, want user override 10.0.0.2", ip)
	}
	if _, err := getHostGatewayIp(dockerRuntime{}, map[string]any{hostGatewayIPKey: "not-an-ip"}); err == nil {
		t.Error("expected error for invalid host-gateway-ip")
	}
}
