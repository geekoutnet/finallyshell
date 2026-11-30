package monitor

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func DaemonJSONEqual(before, after string) bool {
	canonical := func(raw string) []byte {
		if strings.TrimSpace(raw) == "" {
			return []byte("{}")
		}
		doc, err := daemonFields(raw)
		if err != nil {
			return nil
		}
		data, _ := json.Marshal(doc)
		return data
	}
	left, right := canonical(before), canonical(after)
	return left != nil && right != nil && bytes.Equal(left, right)
}

func DaemonDataRoot(raw string) string {
	doc, _ := daemonFields(raw)
	var value string
	_ = json.Unmarshal(doc["data-root"], &value)
	return value
}

type DaemonSettings struct {
	Mirrors                               []string
	Insecure, LogDriver, MaxSize, MaxFile string
	DataRoot, IPv6CIDR, Pools, Cgroup     string
	HTTPProxy, HTTPSProxy, NoProxy        string
	IPv6, LiveRestore, IPTables           bool
}

type daemonAddressPool struct {
	Base string `json:"base"`
	Size int    `json:"size"`
}

var daemonLogSize = regexp.MustCompile(`(?i)^[1-9][0-9]*([kmg]b?)?$`)

func daemonFields(raw string) (map[string]json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if len(raw) > 256<<10 || json.Unmarshal([]byte(raw), &doc) != nil || doc == nil {
		return nil, ErrDockerResourceInput
	}
	return doc, nil
}

func ParseDaemonSettings(raw string) (DaemonSettings, error) {
	var form DaemonSettings
	doc, err := daemonFields(raw)
	if err != nil {
		return form, err
	}
	form.Mirrors, err = DaemonMirrors(raw)
	if err != nil {
		return form, err
	}
	form.IPTables = true
	var insecure, execOpts []string
	var pools []daemonAddressPool
	var logs, proxies map[string]string
	for key, dest := range map[string]any{
		"insecure-registries": &insecure, "log-driver": &form.LogDriver, "log-opts": &logs,
		"data-root": &form.DataRoot, "ipv6": &form.IPv6, "fixed-cidr-v6": &form.IPv6CIDR,
		"default-address-pools": &pools, "live-restore": &form.LiveRestore, "iptables": &form.IPTables,
		"exec-opts": &execOpts, "proxies": &proxies,
	} {
		if value, ok := doc[key]; ok && json.Unmarshal(value, dest) != nil {
			return form, ErrDockerResourceInput
		}
	}
	form.Insecure = strings.Join(insecure, "\n")
	form.MaxSize, form.MaxFile = logs["max-size"], logs["max-file"]
	form.HTTPProxy, form.HTTPSProxy, form.NoProxy = proxies["http-proxy"], proxies["https-proxy"], proxies["no-proxy"]
	for _, opt := range execOpts {
		if value, ok := strings.CutPrefix(opt, "native.cgroupdriver="); ok {
			form.Cgroup = value
		}
	}
	var lines []string
	for _, pool := range pools {
		lines = append(lines, pool.Base+" "+strconv.Itoa(pool.Size))
	}
	form.Pools = strings.Join(lines, "\n")
	return form, nil
}

func WithDaemonSettings(raw string, form DaemonSettings) (string, error) {
	before, err := ParseDaemonSettings(raw)
	if err != nil {
		return "", err
	}
	doc, _ := daemonFields(raw)
	if before.MaxSize != form.MaxSize && form.MaxSize != "" && !daemonLogSize.MatchString(form.MaxSize) {
		return "", ErrDockerResourceInput
	}
	if before.MaxFile != form.MaxFile && form.MaxFile != "" {
		count, err := strconv.ParseUint(form.MaxFile, 10, 31)
		if count == 0 || err != nil {
			return "", ErrDockerResourceInput
		}
	}
	if before.DataRoot != form.DataRoot && form.DataRoot != "" && (!path.IsAbs(form.DataRoot) || strings.ContainsAny(form.DataRoot, "\x00\r\n")) {
		return "", ErrDockerResourceInput
	}
	for _, proxy := range [][2]string{{before.HTTPProxy, form.HTTPProxy}, {before.HTTPSProxy, form.HTTPSProxy}} {
		if proxy[0] == proxy[1] || proxy[1] == "" {
			continue
		}
		u, err := url.Parse(proxy[1])
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return "", ErrDockerResourceInput
		}
	}
	set := func(key string, value any, clear bool) {
		if clear {
			delete(doc, key)
			return
		}
		doc[key], _ = json.Marshal(value)
	}
	setString := func(key, old, value string) {
		if old != value {
			set(key, value, value == "")
		}
	}
	if !slices.Equal(before.Mirrors, form.Mirrors) {
		seen := map[string]bool{}
		for _, mirror := range form.Mirrors {
			key := strings.TrimSuffix(mirror, "/")
			if !validDockerHTTPS(mirror) || seen[key] {
				return "", ErrDockerResourceInput
			}
			seen[key] = true
		}
		set("registry-mirrors", form.Mirrors, len(form.Mirrors) == 0)
	}
	if before.Insecure != form.Insecure {
		entries := strings.Fields(form.Insecure)
		for _, entry := range entries {
			if _, err := netip.ParsePrefix(entry); err != nil && !ValidDockerRegistry(entry) {
				return "", ErrDockerResourceInput
			}
		}
		set("insecure-registries", entries, len(entries) == 0)
	}
	if before.Pools != form.Pools {
		pools, err := parseDaemonPools(form.Pools)
		if err != nil {
			return "", err
		}
		set("default-address-pools", pools, len(pools) == 0)
	}
	if before.IPv6 != form.IPv6 || before.IPv6CIDR != form.IPv6CIDR {
		if form.IPv6CIDR != "" {
			prefix, err := netip.ParsePrefix(form.IPv6CIDR)
			if err != nil || !prefix.Addr().Is6() || prefix.Addr().Is4In6() || prefix.Masked() != prefix {
				return "", ErrDockerResourceInput
			}
		}
		set("ipv6", form.IPv6, !form.IPv6)
		set("fixed-cidr-v6", form.IPv6CIDR, !form.IPv6 || form.IPv6CIDR == "")
	}
	if before.IPTables != form.IPTables {
		set("iptables", form.IPTables, false)
	}
	if before.LiveRestore != form.LiveRestore {
		set("live-restore", form.LiveRestore, false)
	}
	setString("log-driver", before.LogDriver, form.LogDriver)
	setString("data-root", before.DataRoot, form.DataRoot)
	if before.Cgroup != form.Cgroup {
		if form.Cgroup != "" && form.Cgroup != "systemd" && form.Cgroup != "cgroupfs" {
			return "", ErrDockerResourceInput
		}
		var opts []string
		_ = json.Unmarshal(doc["exec-opts"], &opts)
		opts = slices.DeleteFunc(opts, func(opt string) bool { return strings.HasPrefix(opt, "native.cgroupdriver=") })
		if form.Cgroup != "" {
			opts = append(opts, "native.cgroupdriver="+form.Cgroup)
		}
		set("exec-opts", opts, len(opts) == 0)
	}
	for key, fields := range map[string]map[string][2]string{
		"log-opts": {"max-size": {before.MaxSize, form.MaxSize}, "max-file": {before.MaxFile, form.MaxFile}},
		"proxies":  {"http-proxy": {before.HTTPProxy, form.HTTPProxy}, "https-proxy": {before.HTTPSProxy, form.HTTPSProxy}, "no-proxy": {before.NoProxy, form.NoProxy}},
	} {
		values := map[string]string{}
		_ = json.Unmarshal(doc[key], &values)
		changed := false
		for name, field := range fields {
			if field[0] == field[1] {
				continue
			}
			changed = true
			if field[1] == "" {
				delete(values, name)
			} else {
				values[name] = field[1]
			}
		}
		if changed {
			set(key, values, len(values) == 0)
		}
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	return string(data) + "\n", err
}

func parseDaemonPools(raw string) ([]daemonAddressPool, error) {
	var pools []daemonAddressPool
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, ErrDockerResourceInput
		}
		prefix, err := netip.ParsePrefix(fields[0])
		size, sizeErr := strconv.Atoi(fields[1])
		if err != nil || sizeErr != nil || prefix.Masked() != prefix || size < prefix.Bits() || size > prefix.Addr().BitLen() {
			return nil, ErrDockerResourceInput
		}
		pools = append(pools, daemonAddressPool{prefix.String(), size})
	}
	return pools, nil
}

func validDockerHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && ValidDockerRegistry(u.Host) && u.User == nil && !u.ForceQuery &&
		!strings.ContainsAny(raw, "?#\t\r\n\\ ")
}

type DockerSettingsStatus struct {
	Manager, Load, Active, Boot, SocketBoot, Socket, Compose, Package, Host, DowntimeUnit string
	Mirrors, Uninstallable, ComposePackaged                                               bool
}

func ParseDockerSettingsStatus(raw string) (DockerSettingsStatus, error) {
	var status DockerSettingsStatus
	var valid bool
	for line := range strings.SplitSeq(raw, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "manager":
			status.Manager, valid = value, true
		case "LoadState":
			status.Load = value
		case "ActiveState":
			status.Active = value
		case "UnitFileState":
			status.Boot = value
		case "socket-boot":
			status.SocketBoot = value
		case "socket":
			status.Socket = value
		case "compose":
			status.Compose = value
		case "package":
			status.Package = value
		case "host":
			status.Host = value
		case "unit":
			status.DowntimeUnit = value
		case "mirrors":
			status.Mirrors = value == "yes"
		case "uninstallable":
			status.Uninstallable = value == "yes"
		case "compose-packaged":
			status.ComposePackaged = value == "yes"
		}
	}
	if !valid {
		return status, ErrDockerResourceInput
	}
	return status, nil
}

const dockerSettingsSystemd = `command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]`

const dockerSettingsLocal = `
if [ -n "${DOCKER_CONTEXT:-}" ]; then
  endpoint=$(docker 'context' 'inspect' '--format' '{{.Endpoints.docker.Host}}' -- "$DOCKER_CONTEXT" 2>/dev/null)
elif [ -n "${DOCKER_HOST:-}" ]; then
  endpoint=$DOCKER_HOST
else
  endpoint=$(docker 'context' 'inspect' '--format' '{{.Endpoints.docker.Host}}' 2>/dev/null)
fi
`

const dockerSettingsPackage = `
packages=
if command -v apt-get >/dev/null 2>&1; then packages=apt
elif command -v dnf >/dev/null 2>&1; then packages=dnf
elif command -v yum >/dev/null 2>&1; then packages=yum
fi
package_installed() {
  case "$packages" in
    apt) [ "$(dpkg-query '-W' '-f=${db:Status-Status}' "$1" 2>/dev/null || :)" = installed ] ;;
    dnf|yum) rpm '-q' "$1" >/dev/null 2>&1 ;;
    *) return 1 ;;
  esac
}
`

func (cmd DockerCmd) SettingsStatus() string {
	script := "export LC_ALL=C\nprintf 'host=%s\\n' \"$(hostname)\"\n" + dockerSettingsPackage + "printf 'package=%s\\n' \"$packages\"\n"
	script += "if command -v python3 >/dev/null 2>&1; then printf 'mirrors=yes\\n'; fi\n"
	if cmd.Tool == "docker" {
		script += dockerSettingsLocal + `printf 'socket=%s\n' "$endpoint"
case "$endpoint" in unix:///run/docker.sock|unix:///var/run/docker.sock) ;; *) printf 'manager=\n'; exit 0 ;; esac
ctl=systemctl
unit=docker.service
socket_unit=docker.socket
compose=$(docker 'compose' 'version' '--short' 2>/dev/null) || compose=$(docker-compose 'version' '--short' 2>/dev/null)
printf 'compose=%s\n' "$compose"
for package in docker-ce docker.io moby-engine docker; do
 if package_installed "$package"; then printf 'uninstallable=yes\n'; break; fi
done
for package in docker-compose-plugin docker-compose-v2 docker-compose; do
 if package_installed "$package"; then printf 'compose-packaged=yes\n'; break; fi
done
`
	} else if cmd.Tool == "podman" {
		script += `ctl=systemctl
[ "$(id -u)" = 0 ] || ctl='systemctl --user'
unit=podman.socket
socket_unit=
compose=$(podman 'compose' 'version' '--short' 2>/dev/null) || compose=$(podman-compose 'version' '--short' 2>/dev/null)
printf 'compose=%s\n' "$compose"
`
	} else {
		return script + "printf 'manager=\\n'\n"
	}
	return script + "if " + dockerSettingsSystemd + `; then
 printf 'manager=systemd\nunit=%s\n' "$unit"
 $ctl 'show' '--property=LoadState,ActiveState,UnitFileState' "$unit" 2>/dev/null || :
 if [ -n "$socket_unit" ]; then
   printf 'socket-boot=%s\n' "$($ctl 'show' '--property=UnitFileState' '--value' "$socket_unit" 2>/dev/null)"
 fi
else printf 'manager=\n'; fi
`
}

func (cmd DockerCmd) ServiceScript(action string) (string, error) {
	if action != "start" && action != "stop" && action != "restart" && action != "enable" && action != "disable" {
		return "", ErrDockerResourceInput
	}
	var script, operation, check string
	switch cmd.Tool {
	case "docker":
		script = dockerSettingsLocal + dockerRequireLocal
		operation = "systemctl " + dockerQuote(action) + " 'docker.service'"
		if action == "stop" {
			operation = `if [ "$(systemctl 'show' '--property=LoadState' '--value' 'docker.socket')" = loaded ]; then systemctl 'stop' 'docker.socket' 'docker.service'; else systemctl 'stop' 'docker.service'; fi`
		}
		if action == "enable" || action == "disable" {
			operation = `case "$(systemctl 'show' '--property=UnitFileState' '--value' 'docker.socket')" in
enabled|disabled|enabled-runtime) systemctl ` + dockerQuote(action) + ` 'docker.socket' 'docker.service' ;;
*) systemctl ` + dockerQuote(action) + ` 'docker.service' ;;
esac`
		}
		check = "docker 'info' '--format' '{{.ServerVersion}}'"
	case "podman":
		script = "ctl=systemctl\n[ \"$(id -u)\" = 0 ] || ctl='systemctl --user'\n"
		operation = "$ctl " + dockerQuote(action) + " 'podman.socket'"
		if action == "stop" || action == "restart" {
			operation = "$ctl 'stop' 'podman.socket' 'podman.service'"
		}
		if action == "restart" {
			operation += " && $ctl 'start' 'podman.socket'"
		}
	default:
		return "", ErrDockerResourceUnsupported
	}
	script = "export LC_ALL=C\nexec 2>&1\nif ! (" + dockerSettingsSystemd + "); then echo 'systemd is not available on this host.'; exit 1; fi\n" + script
	if action == "enable" || action == "disable" || cmd.Tool == "podman" {
		return script + operation + "\n", nil
	}
	script += "if " + operation + "; then\n"
	if action == "stop" {
		script += "  exit 0\n"
	} else {
		script += "  for i in 1 2 3 4 5 6 7 8 9 10; do\n    if timeout '2' " + check + "; then exit 0; fi\n    sleep '1'\n  done\n"
	}
	return script + `fi
systemctl 'status' 'docker.service' '--no-pager' '-l' || :
journalctl '-u' 'docker.service' '-n' '25' '--no-pager' || :
exit 1
`, nil
}
