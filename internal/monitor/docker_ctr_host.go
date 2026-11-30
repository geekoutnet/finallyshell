package monitor

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// CtrBootScript reads systemd's enablement state. Missing systemd is unknown.
func (cmd DockerCmd) CtrBootScript() string {
	service := "docker.service"
	if cmd.Tool == "podman" {
		service = "podman-restart.service"
	}
	return "export LC_ALL=C\nsystemctl is-enabled " + dockerQuote(service) + " 2>/dev/null || :\n"
}

const CtrListeningScript = "export LC_ALL=C\nss -H -lntu\n"

// CtrPortConflicts reports candidate bindings on listening sockets. The
// daemon still decides whether the address and protocol are available.
func CtrPortConflicts(output string, ports []CtrPort, own []PortBinding) []string {
	var conflicts []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		hostPort := fields[4]
		colon := strings.LastIndexByte(hostPort, ':')
		if colon < 0 {
			continue
		}
		host, number, protocol := strings.Trim(hostPort[:colon], "[]"), hostPort[colon+1:], fields[0]
		for _, port := range ports {
			if port.Host != number || !slices.Contains(port.protocols(), protocol) || !ctrAddressesOverlap(host, port.IP) {
				continue
			}
			if slices.ContainsFunc(own, func(binding PortBinding) bool {
				return strconv.Itoa(binding.HostPort) == number && binding.Proto == protocol && ctrAddressesOverlap(host, binding.HostIP)
			}) {
				continue
			}
			conflicts = append(conflicts, number+"/"+protocol)
		}
	}
	slices.Sort(conflicts)
	return slices.Compact(conflicts)
}

func ctrAddressesOverlap(a, b string) bool {
	if a == "*" || a == "" || b == "" {
		return true
	}
	left, leftErr := netip.ParseAddr(a)
	right, rightErr := netip.ParseAddr(b)
	return leftErr == nil && rightErr == nil && left.Is4() == right.Is4() && (left == right || left.IsUnspecified() || right.IsUnspecified())
}

func (cmd DockerCmd) CtrGroupScript(names []string, interval int, start bool) (string, error) {
	if err := checkRefs(names); err != nil || interval < 0 || interval > 86400 {
		return "", CtrConfigError("group")
	}
	names = slices.Clone(names)
	op, desired := "start", "true false"
	if !start {
		op, desired = "stop", "false false"
		slices.Reverse(names)
	}
	var script strings.Builder
	script.WriteString(scriptHead + "set -eu\ntrap 'exit 1' HUP INT TERM\nchanged=0\n")
	for _, name := range names {
		fmt.Fprintf(&script, `state=$(%s)
case "$state" in *' true') echo %s; exit 1 ;; esac
if [ "$state" != %s ]; then
  if [ "$changed" = 1 ]; then sleep %s; fi
  %s
  changed=1
fi
`, cmd.Line("inspect", "--format", "{{.State.Running}} {{.State.Paused}}", "--", name), dockerQuote("Container is paused: "+name), dockerQuote(desired), dockerQuote(strconv.Itoa(interval)), cmd.Line(op, "--", name))
	}
	return script.String(), nil
}
