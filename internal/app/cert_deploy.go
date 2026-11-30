package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"time"

	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
)

const certDeployRoot = "/etc/ssl/finallyshell"

var errCertDeployment = errors.New("certificate deployment failed")

func certDeployPaths(domain string) (chain, key string) {
	dir := certDeployRoot + "/" + domain
	return dir + "/fullchain.pem", dir + "/privkey.pem"
}

func certDeployCovers(cert certs.Cert, domains []string, now time.Time) bool {
	if len(domains) == 0 || !now.Before(cert.NotAfter) || now.Before(cert.NotBefore) {
		return false
	}
	for _, domain := range domains {
		_, tail, dotted := strings.Cut(domain, ".")
		if !containsCertDomain(cert.Domains, domain) && !(dotted && containsCertDomain(cert.Domains, "*."+tail)) {
			return false
		}
	}
	return true
}

func containsCertDomain(domains []string, domain string) bool {
	for _, candidate := range domains {
		if strings.EqualFold(candidate, domain) {
			return true
		}
	}
	return false
}

// certDeployCommand installs a validated pair from two lines of stdin.
// The lock serializes replacements, and the exit trap restores the prior
// bundle if publication, validation or reload fails.
func certDeployCommand(domain, reload string) (string, error) {
	if !monitor.ValidSiteHost(domain) {
		return "", errCertDeployment
	}
	line := monitor.SystemCommand
	return "set -eu\numask 077\n" +
		"base=" + line(certDeployRoot) + "\n" + "domain=" + line(domain) + `
guard() {
    [ -d "$1" ] && [ ! -L "$1" ]
    attrs=$('stat' '-c' '%u %a' '--' "$1")
    case "$attrs" in '0 '*[2367]?|'0 '*?[2367]) return 1;; '0 '*) return 0;; *) return 1;; esac
}
'guard' '/'
'guard' '/etc'
'guard' '/etc/ssl'
if [ ! -d "$base" ]; then 'mkdir' '-m' '0700' '--' "$base" || [ -d "$base" ]; fi
'guard' "$base"
[ "$('stat' '-c' '%a' '--' "$base")" = '700' ]
exec 9<"$base"
'flock' '-x' '-w' '15' '9'
dir="$base/$domain"
if [ ! -d "$dir" ]; then 'mkdir' '-m' '0700' '--' "$dir"; fi
'guard' "$dir"
[ "$('stat' '-c' '%a' '--' "$dir")" = '700' ]
for name in 'fullchain.pem' 'privkey.pem'; do
    [ ! -L "$dir/$name" ]
    if [ -e "$dir/$name" ]; then
        [ -f "$dir/$name" ] && [ "$('stat' '-c' '%u' '--' "$dir/$name")" = '0' ]
    fi
done
stage=$('mktemp' '-d' "$dir/.deploy-XXXXXXXX")
backup=''
changed=0
cleanup() {
    if [ "$changed" = '1' ]; then
        for name in 'fullchain.pem' 'privkey.pem'; do
            if [ -f "$stage/previous-$name" ]; then
                'mv' '-fT' '--' "$stage/previous-$name" "$dir/$name" || :
            else
                'rm' '-f' '--' "$dir/$name" || :
            fi
        done
    fi
    'rm' '-f' '--' "$stage/fullchain.pem" "$stage/privkey.pem" "$stage/previous-fullchain.pem" "$stage/previous-privkey.pem"
    'rmdir' '--' "$stage"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
'printf' '%s\n' 'CERT_DEPLOY writing'
for name in 'fullchain.pem' 'privkey.pem'; do
    IFS= 'read' '-r' encoded
    'printf' '%s' "$encoded" | 'base64' '-d' >"$stage/$name"
    [ -s "$stage/$name" ]
    'chmod' '0600' '--' "$stage/$name"
    if [ -f "$dir/$name" ]; then
        if [ -z "$backup" ]; then backup=$('mktemp' '-d' "$dir/backup-XXXXXXXX"); fi
        'install' '-m' '0600' '--' "$dir/$name" "$backup/$name"
        'ln' '--' "$backup/$name" "$stage/previous-$name"
    fi
done
changed=1
for name in 'fullchain.pem' 'privkey.pem'; do
    'mv' '-fT' '--' "$stage/$name" "$dir/$name"
done
` + certDeployReloadScript(reload) + `
changed=0
if [ -n "$backup" ]; then 'printf' '%s\n' "$backup"; fi
'printf' '%s\n' 'finallyshell-deployed'
`, nil
}

func certDeployReloadScript(reload string) string {
	if reload == "" {
		return ""
	}
	return "'printf' '%s\\n' 'CERT_DEPLOY reloading'\n" + reload
}

func certDeployInput(store certs.Store, id string, domains []string, now time.Time) (*bytes.Reader, error) {
	cert, bundle, err := store.Get(id)
	if err != nil || bundle.Leaf() == nil || !certDeployCovers(cert, domains, now) {
		return nil, errCertDeployment
	}
	for _, domain := range domains {
		if bundle.Leaf().VerifyHostname(domain) != nil {
			return nil, errCertDeployment
		}
	}
	chain := bundle.FullChainPEM()
	key, err := bundle.KeyPEM()
	if err != nil {
		return nil, errCertDeployment
	}
	defer clear(key)
	if _, err := tls.X509KeyPair(chain, key); err != nil {
		return nil, errCertDeployment
	}
	var input bytes.Buffer
	input.Grow(base64.StdEncoding.EncodedLen(len(chain)) + base64.StdEncoding.EncodedLen(len(key)) + 2)
	for _, data := range [][]byte{chain, key} {
		encoder := base64.NewEncoder(base64.StdEncoding, &input)
		_, _ = encoder.Write(data)
		_ = encoder.Close()
		input.WriteByte('\n')
	}
	return bytes.NewReader(input.Bytes()), nil
}

func (a *App) certDeployWork(s *Session, dialog *systemDialog, id string, domains []string, reload string, done func()) {
	if len(domains) == 0 {
		dialog.failure = locales.DockerSiteDeployFailed()
		return
	}
	script, err := certDeployCommand(domains[0], reload)
	if err != nil {
		dialog.failure = locales.DockerSiteDeployFailed()
		return
	}
	root := a.sitesRoot(s)
	store := certsStore()
	ctx, cancel := context.WithTimeout(systemContext(s), 90*time.Second)
	oldBody := dialog.body
	dialog.busy, dialog.cancel, dialog.body, dialog.consequence = true, cancel, nil, ""
	dialog.output, dialog.failure = "", ""
	progress := func(marker string) {
		a.post(func() {
			if dialog.busy && systemReady(s, dialog.client) {
				if marker == "CERT_DEPLOY writing" {
					dialog.output = locales.DockerSiteDeployWriting()
				} else {
					dialog.output += "\n" + locales.DockerSiteDeployReload()
				}
			}
		})
	}
	go func() {
		defer cancel()
		input, err := certDeployInput(store, id, domains, time.Now())
		var output string
		if err == nil {
			output, err = certDeployRun(ctx, root, script, input, progress)
		}
		a.post(func() {
			if !systemReady(s, dialog.client) {
				return
			}
			dialog.busy, dialog.cancel = false, nil
			dialog.rootDenied = siteRootDenied(err)
			if err != nil {
				dialog.failure = locales.DockerSiteDeployFailed()
				dialog.body = oldBody
				return
			}
			dialog.done, dialog.output = true, locales.DockerSiteDeployDone()
			if output != "" {
				dialog.output += "\n" + locales.SiteBackup(output)
			}
			if done != nil {
				done()
			}
		})
	}()
}

func certDeployRun(ctx context.Context, root systemRunner, script string, input io.Reader, progress func(string)) (string, error) {
	pending := newSystemChunks(4)
	out, _, err := root(ctx, script, input, func(chunk string) {
		// The runner receives private key material. Relay only exact markers.
		if progress != nil {
			pending.add(chunk)
			for _, line := range pending.take(false) {
				if line == "CERT_DEPLOY writing" || line == "CERT_DEPLOY reloading" {
					progress(line)
				}
			}
		}
	})
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[len(lines)-1] != "finallyshell-deployed" {
		return "", errCertDeployment
	}
	var backup string
	for _, line := range lines[:len(lines)-1] {
		if strings.HasPrefix(line, certDeployRoot+"/") && monitor.ValidNginxPath(line) {
			backup = line
		}
	}
	return backup, nil
}
