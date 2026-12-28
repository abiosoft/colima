package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

const daemonFile = "/etc/docker/daemon.json"
const hostGatewayIPKey = "host-gateway-ip"

func getHostGatewayIp(d dockerRuntime, conf map[string]any) (string, error) {
	// get host-gateway ip from the guest
	ip, err := d.guest.RunOutput("sh", "-c", "grep 'host.lima.internal' /etc/hosts | awk -F' ' '{print $1}'")
	if err != nil {
		return "", fmt.Errorf("error retrieving host gateway IP address: %w", err)
	}
	// if set by the user, use the user specified value
	if _, ok := conf[hostGatewayIPKey]; ok {
		if gip, ok := conf[hostGatewayIPKey].(string); ok {
			ip = gip
		}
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

func (d dockerRuntime) createDaemonFile(conf map[string]any, env map[string]string) error {
	if conf == nil {
		conf = map[string]any{}
	}

	// enable buildkit (if not set by user)
	if _, ok := conf["features"]; !ok {
		conf["features"] = map[string]any{
			"buildkit":               true,
			"containerd-snapshotter": true,
		}
	}

	// enable cgroupfs for k3s (if not set by user)
	if _, ok := conf["exec-opts"]; !ok {
		conf["exec-opts"] = []string{"native.cgroupdriver=cgroupfs"}
	} else if opts, ok := conf["exec-opts"].([]string); ok {
		conf["exec-opts"] = append(opts, "native.cgroupdriver=cgroupfs")
	}
	// remove host-gateway-ip if set by the user
	// to avoid clash with systemd configuration
	delete(conf, hostGatewayIPKey)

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
		conf["proxies"] = proxyConf
	}

	b, err := json.MarshalIndent(conf, "", "  ")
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

// stopWithoutLiveRestore stops the docker service so that dockerd stops the running
// containers itself, with their stop signal and stop timeout.
//
// With live-restore enabled, dockerd leaves the containers running when it stops, and the
// guest shutdown then kills them within whatever remains of the VM's stop timeout. So
// live-restore is turned off in the running daemon first, and daemon.json is put back once
// dockerd has stopped, for a VM later started without colima.
func (d dockerRuntime) stopWithoutLiveRestore(ctx context.Context) error {
	log := d.Logger(ctx)

	original, err := d.guest.Read(daemonFile)
	if err != nil {
		// no daemon.json, so no live-restore
		return d.systemctl.Stop("docker.service", false)
	}
	disabled, ok, err := disableLiveRestore([]byte(original))
	if err != nil {
		log.Warnln(fmt.Errorf("error parsing %s: %w", daemonFile, err))
	}
	if !ok {
		return d.systemctl.Stop("docker.service", false)
	}

	if err := d.guest.Write(daemonFile, disabled); err != nil {
		log.Warnln(fmt.Errorf("error disabling live-restore: %w", err))
		return d.systemctl.Stop("docker.service", false)
	}
	if err := d.applyLiveRestoreOff(); err != nil {
		log.Warnln(fmt.Errorf("error disabling live-restore, containers may not be stopped gracefully: %w", err))
	}

	stopErr := d.systemctl.Stop("docker.service", false)

	if err := d.guest.Write(daemonFile, []byte(original)); err != nil {
		log.Warnln(fmt.Errorf("error restoring %s: %w", daemonFile, err))
	}
	return stopErr
}

// liveRestorePollInterval and liveRestorePolls bound the wait for dockerd to apply a reload.
var (
	liveRestorePollInterval = 500 * time.Millisecond
	liveRestorePolls        = 10
)

// applyLiveRestoreOff reloads dockerd and waits until it reports live-restore disabled.
// `systemctl reload docker` only sends SIGHUP: dockerd applies the change afterwards, or
// logs an error and keeps its configuration.
func (d dockerRuntime) applyLiveRestoreOff() error {
	if err := d.systemctl.Reload("docker.service"); err != nil {
		return err
	}
	for i := 0; i < liveRestorePolls; i++ {
		out, err := d.guest.RunOutput("sudo", "docker", "info", "--format", "{{.LiveRestoreEnabled}}")
		if err == nil && strings.TrimSpace(out) == "false" {
			return nil
		}
		time.Sleep(liveRestorePollInterval)
	}
	return fmt.Errorf("dockerd still reports live-restore enabled after reload")
}

// disableLiveRestore returns daemon.json with live-restore set to false, and whether
// live-restore was enabled. The key is kept, as dockerd only reloads options that are
// present in the file.
func disableLiveRestore(daemonJSON []byte) ([]byte, bool, error) {
	var conf map[string]any
	dec := json.NewDecoder(bytes.NewReader(daemonJSON))
	dec.UseNumber() // keep numbers as written
	if err := dec.Decode(&conf); err != nil {
		return nil, false, err
	}
	if enabled, _ := conf["live-restore"].(bool); !enabled {
		return nil, false, nil
	}
	conf["live-restore"] = false
	b, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}
