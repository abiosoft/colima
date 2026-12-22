package docker

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
)

const daemonFile = "/etc/docker/daemon.json"
const hostGatewayIPKey = "host-gateway-ip"

func getHostGatewayIp(d dockerRuntime, conf map[string]any) (string, error) {
	// if set by the user, use the user specified value
	if gip, ok := conf[hostGatewayIPKey].(string); ok && gip != "" {
		if net.ParseIP(gip) == nil {
			return "", fmt.Errorf("invalid host gateway IP address: '%s'", gip)
		}
		return gip, nil
	}
	// get host-gateway ip from the guest
	ip, err := d.guest.RunOutput("sh", "-c", "grep 'host.lima.internal' /etc/hosts | awk -F' ' '{print $1}'")
	if err != nil {
		return "", fmt.Errorf("error retrieving host gateway IP address: %w", err)
	}
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("invalid host gateway IP address: '%s'", ip)
	}

	return ip, nil
}

func resolveHostProxy(hostProxy, hostGateway string) string {
	u, err := url.Parse(hostProxy)
	if err != nil {
		return hostProxy
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil {
		return hostProxy
	}
	for _, ip := range ips {
		if ip.IsLoopback() {
			newHost := hostGateway
			if u.Port() != "" {
				newHost = net.JoinHostPort(newHost, u.Port())
			}
			u.Host = newHost
			hostProxy = u.String()
			break
		}
	}
	return hostProxy
}

// daemonConf returns the configuration to write to daemon.json. It works
// on a copy so the caller's map keeps host-gateway-ip, which
// getHostGatewayIp and addHostGateway still need to read afterwards.
func daemonConf(conf map[string]any) map[string]any {
	out := make(map[string]any, len(conf))
	for k, v := range conf {
		out[k] = v
	}

	// enable buildkit (if not set by user)
	if _, ok := out["features"]; !ok {
		out["features"] = map[string]any{
			"buildkit":               true,
			"containerd-snapshotter": true,
		}
	}

	// enable cgroupfs for k3s. Values from the config file unmarshal as
	// []any rather than []string, so accept both.
	const cgroupfs = "native.cgroupdriver=cgroupfs"
	switch opts := out["exec-opts"].(type) {
	case nil:
		out["exec-opts"] = []string{cgroupfs}
	case []string:
		out["exec-opts"] = appendCgroupfs(opts, cgroupfs)
	case []any:
		strs := make([]string, 0, len(opts))
		for _, o := range opts {
			if str, ok := o.(string); ok {
				strs = append(strs, str)
			}
		}
		out["exec-opts"] = appendCgroupfs(strs, cgroupfs)
	}

	// remove host-gateway-ip if set by the user
	// to avoid clash with systemd configuration
	delete(out, hostGatewayIPKey)
	return out
}

func appendCgroupfs(opts []string, cgroupfs string) []string {
	for _, o := range opts {
		if o == cgroupfs {
			return opts
		}
	}
	return append(opts, cgroupfs)
}

func (d dockerRuntime) createDaemonFile(conf map[string]any, env map[string]string) error {
	if conf == nil {
		conf = map[string]any{}
	}
	// the copy written to daemon.json; conf itself keeps host-gateway-ip
	// for getHostGatewayIp below and for addHostGateway.
	out := daemonConf(conf)

	// add proxy vars if set
	// according to https://docs.docker.com/config/daemon/systemd/#httphttps-proxy
	if vars := d.proxyEnvVars(env); !vars.empty() {
		proxyConf := map[string]any{}
		hostGatewayIP, err := getHostGatewayIp(d, conf)
		if err != nil {
			return err
		}
		if vars.http != "" {
			proxyConf["http-proxy"] = resolveHostProxy(vars.http, hostGatewayIP)
		}
		if vars.https != "" {
			proxyConf["https-proxy"] = resolveHostProxy(vars.https, hostGatewayIP)
		}
		if vars.no != "" {
			proxyConf["no-proxy"] = vars.no
		}
		out["proxies"] = proxyConf
	}

	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("error marshaling daemon.json: %w", err)
	}
	return d.guest.Write(daemonFile, b)
}

func (d dockerRuntime) addHostGateway(conf map[string]any) error {
	// get host-gateway ip from the guest
	ip, err := getHostGatewayIp(d, conf)
	if err != nil {
		return err
	}

	// set host-gateway ip as systemd service file
	content := fmt.Sprintf(systemdUnitFileContent, ip)
	if err := d.guest.Write(systemdUnitFilename, []byte(content)); err != nil {
		return fmt.Errorf("error creating systemd unit file: %w", err)
	}

	return nil
}

func (d dockerRuntime) reloadAndRestartSystemdService() error {
	if err := d.systemctl.DaemonReload(); err != nil {
		return fmt.Errorf("error reloading systemd daemon: %w", err)
	}
	if err := d.systemctl.Restart("docker.service"); err != nil {
		return fmt.Errorf("error restarting docker: %w", err)
	}
	return nil
}

const systemdUnitFilename = "/etc/systemd/system/docker.service.d/docker.conf"
const systemdUnitFileContent string = `
[Service]
LimitNOFILE=infinity
ExecStart=
ExecStart=/usr/bin/dockerd -H fd:// --containerd=/run/containerd/containerd.sock --host-gateway-ip=%s
`
