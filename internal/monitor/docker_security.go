package monitor

import (
	"encoding/json"
	"slices"
	"strings"
)

func (cmd DockerCmd) TrivyScanScript(ref string) (string, error) {
	if cmd.Tool != "docker" {
		return "", ErrDockerResourceUnsupported
	}
	if !ValidImageID(ref) && !ValidImageReference(ref) {
		return "", ErrDockerResourceInput
	}
	cmd.Sudo = false
	return "set -eu\nexec 2>&1\n" + dockerSettingsLocal + dockerRequireLocal +
		"image=$(" + cmd.Line("image", "inspect", "--format", "{{.Id}}", "--", ref) + ")\n" +
		`t=$(mktemp -d)
cleanup() {
  if [ -s "$t/cid" ]; then docker 'rm' '-f' "$(cat "$t/cid")" >/dev/null 2>&1 || :; fi
  rm -rf -- "$t"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$t/report"
` + cmd.Line("pull", "aquasec/trivy:latest") + "\n" +
		"echo 'Exporting selected image for Trivy…'\n" + cmd.Line("image", "save", "--output") + " \"$t/image.tar\" \"$image\"\n" +
		cmd.Line("run", "--rm", "--pull=never", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only", "--tmpfs", "/tmp", "--cidfile") + " \"$t/cid\" " +
		"'--mount' \"type=bind,source=$t/image.tar,target=/scan/image.tar,readonly\" " +
		"'--mount' 'type=volume,source=finallyshell-trivy-cache,target=/root/.cache/trivy' " +
		"'--mount' \"type=bind,source=$t/report,target=/report\" " +
		"'aquasec/trivy:latest' 'image' '--scanners' 'vuln' '--format' 'json' '--output' '/report/findings.json' '--input' '/scan/image.tar'\n" +
		"printf '\\n--- finallyshell trivy report ---\\n'\ncat \"$t/report/findings.json\"\n", nil
}

type TrivyFinding struct {
	ID, Severity, Package, InstalledVersion, FixedVersion, Target string
}

func ParseTrivyScan(raw string) ([]TrivyFinding, error) {
	var report struct {
		SchemaVersion int
		Results       []struct {
			Target          string
			Vulnerabilities []struct {
				VulnerabilityID, PkgName, Severity, InstalledVersion, FixedVersion string
			}
		}
	}
	if _, report, ok := strings.Cut(raw, "--- finallyshell trivy report ---\n"); ok {
		raw = report
	}
	start := strings.Index(raw, "{")
	if start == -1 || json.NewDecoder(strings.NewReader(raw[start:])).Decode(&report) != nil || report.SchemaVersion == 0 && report.Results == nil {
		return nil, ErrDockerResourceInput
	}
	var findings []TrivyFinding
	for _, result := range report.Results {
		for _, item := range result.Vulnerabilities {
			findings = append(findings, TrivyFinding{item.VulnerabilityID, item.Severity, item.PkgName, item.InstalledVersion, item.FixedVersion, result.Target})
		}
	}
	order := []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"}
	rank := func(severity string) int {
		if i := slices.Index(order, severity); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(findings, func(a, b TrivyFinding) int { return rank(a.Severity) - rank(b.Severity) })
	return findings, nil
}

type DockerBaselineFinding struct {
	Check, Detail string
}

func (cmd DockerCmd) BaselineScript() (string, error) {
	if cmd.Tool != "docker" {
		return "", ErrDockerResourceUnsupported
	}
	return dockerSettingsLocal + dockerRequireLocal + "exec python3 '-c' " + dockerQuote(dockerBaselinePython), nil
}

const dockerBaselinePython = `import json, os, pathlib, shutil, subprocess

def run(*args):
    return subprocess.check_output(args, stderr=subprocess.DEVNULL, text=True).strip()

def optional(*args):
    try: return run(*args)
    except (OSError, subprocess.CalledProcessError): return ''

def perms(path):
    return optional('stat', '-L', '-c', '%a %U %G', path).split()

docker = ['docker']
ids = run(*docker, 'ps', '-q', '--no-trunc').splitlines()
containers = []
for offset in range(0, len(ids), 64):
    for row in run(*docker, 'inspect', '--format', '{"Name":{{json .Name}},"HostConfig":{{json .HostConfig}}}', *ids[offset:offset+64]).splitlines():
        obj = json.loads(row)
        cfg = obj['HostConfig']
        containers.append({'Name': obj['Name'], 'HostConfig': {k: cfg[k] for k in (
            'Privileged', 'NetworkMode', 'PidMode', 'Binds', 'Mounts', 'CapAdd', 'SecurityOpt') if k in cfg}})

pid = optional('systemctl', 'show', '--value', '--property=MainPID', 'docker.service')
if not pid.isdecimal() or pid in ('0', '1'):
    raise SystemExit('Could not identify the local Docker service process.')
proc = pathlib.Path('/proc') / pid
if (proc / 'comm').read_text().strip() != 'dockerd':
    raise SystemExit('The system service is not dockerd.')
args = [os.fsdecode(arg) for arg in (proc / 'cmdline').read_bytes().split(b'\0') if arg]
config_path = '/etc/docker/daemon.json'
for index, arg in enumerate(args):
    if arg.startswith('--config-file='): config_path = arg.split('=',1)[1]
    elif arg == '--config-file' and index + 1 < len(args): config_path = args[index + 1]
try:
    with open(config_path, encoding='utf-8') as file: config = json.load(file)
except FileNotFoundError: config = {}
config = {key: config.get(key) for key in ('hosts', 'tlsverify', 'userns-remap', 'icc', 'no-new-privileges') if key in config}
flags = []
for index, arg in enumerate(args):
    if arg == '--userns-remap' and index + 1 < len(args):
        flags.append(arg + '=' + args[index + 1])
    elif arg.startswith(('-H', '--host', 'tcp://', '--tlsverify', '--userns-remap=', '--icc', '--no-new-privileges')):
        flags.append(arg)
paths = ['/etc/docker']
for unit in ('docker.service', 'docker.socket'):
    paths.append(optional('systemctl', 'show', '--value', '--property=FragmentPath', unit) or '/usr/lib/systemd/system/'+unit)
audit = optional('auditctl', '-l')
group = optional('getent', 'group', 'docker').split(':')
members = group[3].split(',') if len(group) == 4 else []
if len(group) == 4:
    members += [line.split(':')[0] for line in optional('getent', 'passwd').splitlines() if len(line.split(':')) == 7 and line.split(':')[3] == group[2]]
print(json.dumps({'socket':perms('/run/docker.sock'), 'members':','.join(sorted(set(filter(None,members)))), 'args':flags,
                  'config':config, 'files':{path:perms(path) for path in paths}, 'containers':containers,
                  'audit':bool(shutil.which('auditctl') and any('/usr/bin/docker' in line.split() for line in audit.splitlines()))}))
`

func ParseDockerBaseline(raw string) ([]DockerBaselineFinding, error) {
	var state struct {
		Socket, Args []string
		Members      string
		Files        map[string][]string
		Audit        bool
		Config       struct {
			Hosts           []string
			TLSVerify       bool   `json:"tlsverify"`
			UserNS          string `json:"userns-remap"`
			ICC             bool   `json:"icc"`
			NoNewPrivileges bool   `json:"no-new-privileges"`
		}
		Containers []struct {
			Name       string
			HostConfig struct {
				Privileged                 bool
				NetworkMode, PidMode       string
				Binds, CapAdd, SecurityOpt []string
				Mounts                     []struct{ Source string }
			}
		}
	}
	if json.Unmarshal([]byte(raw), &state) != nil || state.Socket == nil {
		return nil, ErrDockerResourceInput
	}
	var findings []DockerBaselineFinding
	add := func(check, detail string) { findings = append(findings, DockerBaselineFinding{check, detail}) }
	if !slices.Equal(state.Socket, []string{"660", "root", "docker"}) {
		add("socket", "/run/docker.sock  "+strings.Join(state.Socket, " "))
	}
	if state.Members != "" {
		add("members", state.Members)
	}
	var paths []string
	for path := range state.Files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		mode := "644"
		if path == "/etc/docker" {
			mode = "755"
		}
		if fields := state.Files[path]; len(fields) != 3 || fields[0] != mode || fields[1] != "root" {
			add("files", path+"  "+strings.Join(fields, " "))
		}
	}
	if !state.Audit {
		add("audit", "/usr/bin/docker")
	}
	config := state.Config
	hosts := slices.Clone(config.Hosts)
	for _, flag := range state.Args {
		if offset := strings.Index(flag, "tcp://"); offset >= 0 {
			hosts = append(hosts, flag[offset:])
		}
		switch flag {
		case "--tlsverify", "--tlsverify=true":
			config.TLSVerify = true
		case "--tlsverify=false":
			config.TLSVerify = false
		case "--icc=false":
			config.ICC = false
		case "--icc=true", "--icc":
			config.ICC = true
		case "--no-new-privileges=true", "--no-new-privileges":
			config.NoNewPrivileges = true
		case "--no-new-privileges=false":
			config.NoNewPrivileges = false
		}
		if value, ok := strings.CutPrefix(flag, "--userns-remap="); ok {
			config.UserNS = value
		}
	}
	seen := map[string]bool{}
	for _, host := range hosts {
		if strings.HasPrefix(host, "tcp://") && !config.TLSVerify && !seen[host] {
			add("tcp", host)
			seen[host] = true
		}
	}
	if config.UserNS == "" {
		add("userns", "userns-remap")
	}
	// ICC defaults to true when neither the daemon configuration nor flags set it.
	var keys struct{ Config map[string]json.RawMessage }
	_ = json.Unmarshal([]byte(raw), &keys)
	if config.ICC || keys.Config["icc"] == nil && !slices.Contains(state.Args, "--icc=false") {
		add("icc", "icc")
	}
	if !config.NoNewPrivileges {
		add("nnp", "no-new-privileges")
	}
	for _, row := range state.Containers {
		name, cfg := strings.TrimPrefix(row.Name, "/"), row.HostConfig
		if cfg.Privileged {
			add("privileged", name)
		}
		if cfg.NetworkMode == "host" {
			add("network", name)
		}
		if cfg.PidMode == "host" {
			add("pid", name)
		}
		isSocket := func(source string) bool { return source == "/var/run/docker.sock" || source == "/run/docker.sock" }
		if slices.ContainsFunc(cfg.Binds, func(bind string) bool { source, _, _ := strings.Cut(bind, ":"); return isSocket(source) }) ||
			slices.ContainsFunc(cfg.Mounts, func(mount struct{ Source string }) bool { return isSocket(mount.Source) }) {
			add("mount", name)
		}
		if slices.ContainsFunc(cfg.CapAdd, func(cap string) bool {
			return strings.EqualFold(strings.TrimPrefix(cap, "CAP_"), "SYS_ADMIN") || strings.EqualFold(cap, "ALL")
		}) {
			add("cap", name)
		}
	}
	return findings, nil
}
