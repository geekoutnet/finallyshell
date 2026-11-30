package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const dockerSettingsFakeStatus = "host=example\nmanager=systemd\nLoadState=loaded\nActiveState=active\nUnitFileState=enabled\nsocket=unix:///var/run/docker.sock\nunit=docker.service\ncompose=5.8.1\npackage=apt\nmirrors=yes\nuninstallable=yes\ncompose-packaged=yes\n"

func dockerSettingsTestApp(t *testing.T) (*App, *fakePlatform, *Session, *ui.Tester, *dockerSettingsPage, chan resourceTestCall) {
	t.Helper()
	a, p, s, tt, _, calls := resourceTestApp(t)
	prior := s.overview.docker.run
	s.overview.docker.run = func(ctx context.Context, client *ssh.Client, script string, progress func(string)) (string, error) {
		switch {
		case strings.Contains(script, "printf 'host="):
			calls <- resourceTestCall{script}
			if !strings.Contains(script, "socket_unit=") {
				return "host=example\nmanager=\npackage=apt\n", nil
			}
			return dockerSettingsFakeStatus, nil
		case strings.Contains(script, "journalctl"):
			calls <- resourceTestCall{script}
			return "synthetic service failure", errors.New("service failed")
		case strings.Contains(script, "aquasec/trivy:latest"):
			calls <- resourceTestCall{script}
			return `{"Results":[{"Target":"alpine","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-12345","PkgName":"busybox","Severity":"HIGH","InstalledVersion":"1.1","FixedVersion":"1.2"}]}]}`, nil
		case strings.Contains(script, "'image' 'ls'"):
			calls <- resourceTestCall{script}
			return `{"ID":"aabbccddeeff","Repository":"alpine","Tag":"3.22"}`, nil
		case strings.Contains(script, "ThreadPoolExecutor"):
			calls <- resourceTestCall{script}
			return `{"url":"https://mirror.example","status":"ok","ms":12}`, nil
		case strings.Contains(script, "getent"):
			calls <- resourceTestCall{script}
			return `{"socket":["660","root","docker"],"members":"tester","config":{"icc":false,"no-new-privileges":true,"userns-remap":"default"},"audit":true}`, nil
		default:
			return prior(ctx, client, script, progress)
		}
	}
	a.openPanelTab(s, tabDocker)
	s.docker.section = dockerSecSettings
	tt.Frame()
	settings := a.dockerSettings(s)
	p.until(t, "settings loaded", func() bool { return settings.status.read })
	tt.Frame()
	return a, p, s, tt, settings, calls
}

func TestDockerSettingsBuiltinCatalog(t *testing.T) {
	_, _, s, tt, settings, _ := dockerSettingsTestApp(t)
	var unexpected atomic.Int32
	s.overview.docker.run = func(context.Context, *ssh.Client, string, func(string)) (string, error) {
		unexpected.Add(1)
		return "", errors.New("unexpected settings command")
	}
	const catalogVersion = "2026.11.30"
	want := locales.DockerAppCatalog(36, catalogVersion)
	for _, mode := range []int{0, dockerSetCatalogMode, 2, dockerSetCatalogMode, 1, dockerSetCatalogMode, 0} {
		settings.mode = mode
		tt.Frame()
		tt.Frame()
		if mode == dockerSetCatalogMode {
			wantTexts(t, tt, "local app catalog", want)
		}
	}
	settings.mode = dockerSetCatalogMode
	settings.status = dockerResourceLoad[monitor.DockerSettingsStatus]{}
	tt.Frame()
	tt.Frame()
	wantTexts(t, tt, "catalog without a daemon status read", want)
	if settings.status.loading || settings.status.request != nil {
		t.Fatal("catalog started a settings status request")
	}
	if s.docker.apps.reading || s.docker.apps.read || s.docker.apps.catalog != nil || unexpected.Load() != 0 {
		t.Fatalf("settings tab started a store or SSH read: %d commands", unexpected.Load())
	}
}

func TestDockerSettingsUIService(t *testing.T) {
	a, p, s, tt, settings, calls := dockerSettingsTestApp(t)
	wantTexts(t, tt, "service state", "5.8.1", locales.DockerSetAlreadyEnabled())
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSetStart()); !ok || !button.Disabled {
		t.Fatal("start should require a stopped service")
	}
	if reason := settings.serviceReason(s, "start"); reason != locales.DockerSetAlreadyActive() {
		t.Fatal(reason)
	}
	resourceClickButton(t, tt, locales.DockerSetStop())
	resourceClickButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "'stop' 'docker.socket' 'docker.service'")
	resourceClickButton(t, tt, locales.DockerSetStop())
	resourceClickButton(t, tt, locales.DockerSetStop())
	resourceCall(t, calls, "'stop' 'docker.socket' 'docker.service'")
	p.until(t, "failure visible", func() bool { return tt.HasText(locales.DockerActionFailed()) })
	wantTexts(t, tt, "remote failure detail", "synthetic service failure")
	resourceClickButton(t, tt, locales.Close())
	a.openDockerUninstall(s, settings)
	tt.Frame()
	wantTexts(t, tt, "shared runtimes", locales.DockerSetKeepRuntime())
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSetUninstall()); !ok || !button.Disabled {
		t.Fatal("uninstall must require the host name")
	}
	resourceType(t, tt, locales.DockerSetTypeHost("example"), "example")
	resourceClickButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "The hostname changed.")
	settings.tool.Tool = "podman"
	if reason := settings.uninstallReason(s); reason != locales.DockerResPodman() {
		t.Fatal(reason)
	}
}

func TestDockerSettingsUIRecovery(t *testing.T) {
	a, p, s, tt, settings, calls := dockerSettingsTestApp(t)
	s.overview.docker.d.State = monitor.DockerDown
	settings.status.rows.Active = "inactive"
	tt.Frame()
	resourceClickButton(t, tt, locales.DockerSetStart())
	resourceClickButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "'start' 'docker.service'")
	resourceClickButton(t, tt, locales.DockerSetStart())
	resourceClickButton(t, tt, locales.DockerSetStart())
	resourceCall(t, calls, "'start' 'docker.service'")
	p.until(t, "start finished", func() bool { return settings.dialogs.work == nil && !s.overview.docker.loading })
	settings.dialogs.closeDialog()
	s.overview.docker.d = monitor.Docker{}
	tt.Frame()
	resourceClickButton(t, tt, locales.DockerSetInstall())
	resourceClickButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "get.docker.com")
	a.openDockerInstall(s, settings)
	tt.Frame()
	resourceClickButton(t, tt, locales.DockerSetInstall())
	resourceCall(t, calls, "download 'https://get.docker.com'")
}

func TestDockerSettingsUISecurity(t *testing.T) {
	a, p, s, tt, settings, calls := dockerSettingsTestApp(t)
	settings.mode = 2
	tt.Frame()
	resourceClickButton(t, tt, locales.DockerSetBaseline())
	resourceClickButton(t, tt, locales.DockerSetBaseline())
	resourceCall(t, calls, "getent")
	p.until(t, "baseline findings", func() bool { return tt.HasText(locales.DockerSetRiskMembers()) })
	a.openDockerTrivy(s, settings)
	tt.Frame()
	p.until(t, "local images", func() bool { return settings.security.images.read })
	resourceClickButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "aquasec/trivy:latest")
	a.openDockerTrivy(s, settings)
	tt.Frame()
	p.until(t, "local images", func() bool { return settings.security.images.read && !settings.security.images.loading })
	clickNamed(t, tt, locales.DockerSetPickImage())
	if err := tt.ChooseMenuItem("alpine:3.22"); err != nil {
		t.Fatal(err)
	}
	resourceClickButton(t, tt, locales.DockerSetImageScan())
	resourceCall(t, calls, "'--format' '{{.Id}}' '--' 'alpine:3.22'")
	p.until(t, "Trivy findings", func() bool { return tt.HasText("CVE-2026-12345") })
	page := a.dockerResources(s)
	a.openDaemonConfig(s, page)
	tt.Frame()
	p.until(t, "daemon", func() bool { return tt.HasText(locales.DockerSetCommon()) })
	clickNamed(t, tt, locales.DockerSysMirrors())
	resourceClickButton(t, tt, locales.DockerSetMirrorCheckAll())
	resourceCall(t, calls, "ThreadPoolExecutor")
	p.until(t, "mirror response", func() bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), "12 ms") })
}

func TestDockerSettingsScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR not set")
	}
	for _, language := range []string{"en", "zh-Hans"} {
		for _, dark := range []bool{false, true} {
			for _, width := range []int{1280, 900} {
				appearance, height := "light", 820
				if dark {
					appearance = "dark"
				}
				if width == 900 {
					height = 600
				}
				name := fmt.Sprintf("%s-%s-%dx%d", language, appearance, width, height)
				t.Run(name, func(t *testing.T) {
					a, p, s, tt, settings, _ := dockerSettingsTestApp(t)
					p.SetLocale(language)
					tt.SetDark(dark)
					tt.SetSize(width, height)
					shot := func(scene string) {
						tt.Frame()
						tt.Frame()
						saveShot(t, tt, "docker-settings-"+scene+"-"+name+".png")
					}
					shot("service")
					settings.mode = 1
					page := a.dockerResources(s)
					a.openDaemonConfig(s, page)
					tt.Frame()
					p.until(t, "daemon form ready", func() bool { return tt.HasText(locales.DockerSetLogDriver()) })
					shot("daemon")
					clickNamed(t, tt, locales.DockerSysMirrors())
					shot("mirrors")
					clickNamed(t, tt, locales.DockerSysRaw())
					shot("raw")
					page.closeDialog()
					settings.mode = 2
					settings.security.checked = true
					settings.security.baseline = []monitor.DockerBaselineFinding{{Check: "members", Detail: "deploy, tester"}}
					settings.security.scanned = "alpine:3.22"
					settings.security.findings = []monitor.TrivyFinding{{ID: "CVE-2026-12345", Severity: "HIGH", Package: "busybox", InstalledVersion: "1.37.0-r13", FixedVersion: "1.37.0-r14"}}
					shot("security")
					s.overview.docker.d = monitor.Docker{}
					settings = a.dockerSettings(s)
					a.openDockerInstall(s, settings)
					shot("install")
				})
			}
		}
	}
}
