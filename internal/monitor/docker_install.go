package monitor

import "strings"

const dockerInstallHead = `set -eu
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
exec 2>&1
[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || { echo 'Requires Linux and root.'; exit 1; }
`

const dockerDownload = `download() {
  if command -v curl >/dev/null 2>&1; then curl '--proto' '=https' '--proto-redir' '=https' '-fsSL' '--retry' '2' '--connect-timeout' '15' '-o' "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then wget '--https-only' '--timeout=30' '-O' "$2" "$1"
  else echo 'Install curl or wget first.'; return 1; fi
}
`

const dockerInstallTemp = `t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
`

func DockerInstallScript(method, mirror string) (string, error) {
	script := dockerInstallHead + `if command -v docker >/dev/null 2>&1; then echo 'Docker is already installed.'; exit 1; fi
`
	switch method {
	case "official":
		args := ""
		switch mirror {
		case "":
		case "Aliyun", "AzureChinaCloud":
			args = " '--mirror' " + dockerQuote(mirror)
		default:
			if !validDockerHTTPS(mirror) {
				return "", ErrDockerResourceInput
			}
			args = ""
			script += "export DOWNLOAD_URL=" + dockerQuote(mirror) + "\n"
		}
		script += dockerDownload + dockerInstallTemp + "download 'https://get.docker.com' \"$t/get-docker.sh\"\nsh \"$t/get-docker.sh\"" + args + "\n"
	case "distribution":
		if mirror != "" {
			return "", ErrDockerResourceInput
		}
		script += dockerSettingsPackage + `case "$packages" in
apt)
  apt-get 'update'
  compose=docker-compose
  if apt-cache 'show' 'docker-compose-v2' >/dev/null 2>&1; then compose=docker-compose-v2; fi
  apt-get 'install' '-y' 'docker.io' "$compose" ;;
dnf|yum)
  if "$packages" 'list' 'moby-engine' >/dev/null 2>&1; then engine=moby-engine; else engine=docker; fi
  if "$packages" 'list' 'docker-compose-plugin' >/dev/null 2>&1; then compose=docker-compose-plugin; else compose=docker-compose; fi
  "$packages" 'install' '-y' "$engine" "$compose" ;;
*) echo 'No supported distribution package manager.'; exit 1 ;;
esac
`
	default:
		return "", ErrDockerResourceInput
	}
	return script + "if " + dockerSettingsSystemd + "; then systemctl 'enable' '--now' 'docker.service'; fi\ndocker 'version' '--format' '{{.Server.Version}}'\n", nil
}

func (cmd DockerCmd) ComposeUpgradeScript(method string) (string, error) {
	if cmd.Tool != "docker" {
		return "", ErrDockerResourceUnsupported
	}
	script := dockerInstallHead + dockerSettingsLocal + dockerRequireLocal
	switch method {
	case "distribution":
		return script + dockerSettingsPackage + `case "$packages" in
apt)
  apt-get 'update'
  for package in docker-compose-plugin docker-compose-v2 docker-compose; do
    if [ "$(dpkg-query '-W' '-f=${db:Status-Status}' "$package" 2>/dev/null || :)" = installed ]; then
      apt-get 'install' '-y' '--only-upgrade' "$package"
      exit 0
    fi
  done ;;
dnf|yum)
  for package in docker-compose-plugin docker-compose; do
    if rpm '-q' "$package" >/dev/null 2>&1; then "$packages" 'upgrade' '-y' "$package"; exit 0; fi
  done ;;
esac
echo 'No distribution-managed Compose package is installed.'
exit 1
`, nil
	case "official":
		return script + dockerDownload + dockerInstallTemp + `arch=$(uname -m)
case "$arch" in x86_64|aarch64|armv7|ppc64le|s390x|riscv64) ;; *) echo 'Unsupported Compose release architecture.'; exit 1 ;; esac
asset="docker-compose-linux-$arch"
base='https://github.com/docker/compose/releases/latest/download'
download "$base/$asset" "$t/$asset"
download "$base/$asset.sha256" "$t/$asset.sha256"
sum=$(awk 'NR==1 {print $1}' "$t/$asset.sha256")
case "$sum" in ''|*[!0-9a-fA-F]*) echo 'Invalid Compose checksum.'; exit 1 ;; esac
[ "${#sum}" -eq 64 ] || { echo 'Invalid Compose checksum.'; exit 1; }
printf '%s  %s\n' "$sum" "$t/$asset" | sha256sum '-c' '-'
dir='/usr/local/lib/docker/cli-plugins'
install '-d' '-m' '0755' "$dir"
staged=$(mktemp "$dir/.docker-compose.XXXXXXXX")
trap 'rm -rf -- "$t"; rm -f -- "$staged"' EXIT
install '-m' '0755' "$t/$asset" "$staged"
"$staged" 'version' '--short'
mv '-fT' '--' "$staged" "$dir/docker-compose"
docker 'compose' 'version' '--short'
`, nil
	default:
		return "", ErrDockerResourceInput
	}
}

const dockerRequireLocal = `case "$endpoint" in unix:///run/docker.sock|unix:///var/run/docker.sock) ;; *) echo 'Docker is not using the local system socket.'; exit 1 ;; esac
unset DOCKER_CONTEXT DOCKER_HOST DOCKER_TLS DOCKER_TLS_VERIFY DOCKER_CERT_PATH
export DOCKER_HOST='unix:///run/docker.sock'
`

func (cmd DockerCmd) UninstallScript(host string, removeData bool) (string, error) {
	if cmd.Tool != "docker" {
		return "", ErrDockerResourceUnsupported
	}
	if !ValidDockerRegistry(host) || strings.Contains(host, ":") {
		return "", ErrDockerResourceInput
	}
	script := dockerInstallHead + "[ \"$(hostname)\" = " + dockerQuote(host) + " ] || { echo 'The hostname changed.'; exit 1; }\n" + dockerSettingsLocal + dockerRequireLocal + dockerSettingsPackage + `
case "$packages" in
apt) candidates='docker-ce docker-ce-cli docker-ce-rootless-extras docker-buildx-plugin docker-compose-plugin docker.io docker-compose-v2 docker-compose' ;;
dnf|yum) candidates='docker-ce docker-ce-cli docker-ce-rootless-extras docker-buildx-plugin docker-compose-plugin moby-engine docker docker-compose' ;;
*) echo 'No supported distribution package manager.'; exit 1 ;;
esac
set --
for package in $candidates; do
  package_installed "$package" || continue
  set -- "$@" "$package"
done
[ "$#" -gt 0 ] || { echo 'No distribution-managed Docker packages were found.'; exit 1; }
`
	if removeData {
		script += `[ ! -L /var/lib/docker ] || { echo '/var/lib/docker is a symbolic link.'; exit 1; }
`
	}
	// dpkg and rpm erase only the named packages and check reverse dependencies.
	// Use the same exact package list in the dry run and real transaction.
	script += `remove_docker_packages() {
  case "$packages" in
    apt) dpkg "$@" ;;
    dnf|yum) rpm "$@" ;;
  esac
}
case "$packages" in
  apt) check=--no-act; set -- '--no-force-all' '--remove' "$@" ;;
  dnf|yum) check=--test; set -- '--erase' "$@" ;;
esac
if ! remove_docker_packages "$check" "$@"; then
  echo 'Could not verify Docker package removal without affecting other packages. Ask an administrator to review the package transaction.'
  exit 1
fi
`
	script += "if " + dockerSettingsSystemd + `; then
  if [ "$(systemctl 'show' '--property=LoadState' '--value' 'docker.socket')" = loaded ]; then
    systemctl 'stop' 'docker.socket' 'docker.service'
  else systemctl 'stop' 'docker.service'; fi
fi
remove_docker_packages "$@"
`
	if removeData {
		script += "rm '-rf' '--one-file-system' '--' '/var/lib/docker'\n"
	}
	return script, nil
}
