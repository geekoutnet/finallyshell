package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type siteBaoTaLiveLab struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	AdminUser   string `json:"admin_user"`
	AdminKey    string `json:"admin_key"`
	User        string `json:"ordinary_user"`
	Key         string `json:"ordinary_key"`
	PanelURL    string `json:"panel_url"`
}

// The lab operator supplies an offline-verified host fingerprint and an
// isolated VMware endpoint. Keep the login entry and keys out of test output.
func TestSiteBaoTaPanelLive(t *testing.T) {
	path := os.Getenv("FINALLYSHELL_TEST_BAOTA_LAB")
	if path == "" {
		t.Skip("requires the dedicated BaoTa VMware lab descriptor")
	}
	data, err := os.ReadFile(path)
	var lab siteBaoTaLiveLab
	if err != nil || json.Unmarshal(data, &lab) != nil {
		t.Fatal("could not read the private lab descriptor")
	}
	endpoint, err := netip.ParseAddrPort(lab.Address)
	panel, panelErr := url.Parse(lab.PanelURL)
	if err != nil || endpoint.Addr().String() != "127.0.0.1" || endpoint.Port() == 0 ||
		panelErr != nil || panel.Hostname() != "127.0.0.1" || panel.Port() == "" || panel.User != nil || panel.Path == "" ||
		panel.Scheme != "http" && panel.Scheme != "https" || lab.AdminUser == "" || lab.User == "" || lab.User == lab.AdminUser ||
		!filepath.IsAbs(lab.AdminKey) || !filepath.IsAbs(lab.Key) || lab.AdminKey == lab.Key || !strings.HasPrefix(lab.Fingerprint, "SHA256:") {
		t.Fatal("requires two distinct key logins to an isolated loopback relay and a guest-loopback panel")
	}
	browser := os.Getenv("FINALLYSHELL_TEST_BAOTA_BROWSER")
	if !filepath.IsAbs(browser) {
		t.Fatal("requires a locally installed Chromium executable for the isolated profile")
	}
	a, platform, s, privilege := siteSelectionFixture(t)
	platform.SetLocale("zh-Hans")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	known := filepath.Join(t.TempDir(), "known_hosts")
	dial := func(user, key string) (*ssh.Client, sshx.PeerIdentity) {
		t.Helper()
		host := &config.Host{Addr: endpoint.Addr().String(), Port: int(endpoint.Port()), User: user, Auth: config.AuthKey, KeyPath: key}
		c, peer, err := sshx.DialWithPeer(ctx, host, sshx.Options{KnownHosts: known, AskHostKey: func(q *sshx.HostKeyQuestion) {
			q.Answer <- q.KeyType == ssh.KeyAlgoED25519 && q.Fingerprint == lab.Fingerprint
		}})
		if err != nil || peer.Endpoint != lab.Address || peer.Fingerprint != lab.Fingerprint || c.User() != user {
			t.Fatal("isolated SSH authentication or fixed host key verification failed")
		}
		t.Cleanup(func() { c.Close() })
		return c, peer
	}
	ordinary, _ := dial(lab.User, lab.Key)
	if _, _, err := monitor.RunScript(ctx, ordinary, monitor.NginxProcessesCommand); err != nil {
		t.Fatal("ordinary account could not run the read-only scan")
	}
	// The positive is a separately configured administrator in the disposable
	// lab. The desktop uses its existing rights and must not ask for elevation.
	s.client, s.sshPeer = dial(lab.AdminUser, lab.AdminKey)
	a.openPanelTab(s, tabSystem)
	a.openServerPage(s, serverSecSites)
	if !a.setSiteReadOnly(s, true) {
		t.Fatal("could not open the live read-only instances view")
	}
	a.browserKernels.loaded = true
	w := a.desktopOpen(s, appBrowser, nil)
	if w == nil {
		t.Fatal("could not open the desktop browser view")
	}
	state := w.state.(*desktopBrowserState)
	state.discovering = false
	state.choice = desktopBrowserChoice{name: "Chromium", path: browser}
	state.choices = []desktopBrowserChoice{state.choice}
	finished := make(chan bool, 1)
	state.launch = func(run *desktopBrowserRun, target string) (desktopBrowserProcess, error) {
		cmd := run.choice.command(run.ctx, run.profile, run.addr, target, false)
		cmd.Args = append(cmd.Args[:len(cmd.Args)-1], "--headless", "--dump-dom", "--disable-background-networking", "--timeout=12000", target)
		var dom bytes.Buffer
		cmd.Stdout = &dom
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return siteBaoTaLiveBrowser{desktopBrowserCommand{cmd}, &dom, finished}, nil
	}
	t.Cleanup(func() { a.desktopClose(w) })

	tt := ui.NewTester(a.View, 1320, 900)
	tt.SetLocale("zh-Hans")
	platform.tt = tt
	tt.Frame()
	page := &s.server.sites
	var selected monitor.NginxProcess
	platform.until(t, "BaoTa master from the production SSH scan", func() bool {
		for _, p := range page.processScan.Processes {
			if p.Executable == "/www/server/nginx/sbin/nginx" {
				selected = p
				return true
			}
		}
		return false
	})
	// Exercise the permissions even if this account cannot discover a candidate.
	ok, err := monitor.ProbeBaoTaNginx(ctx, func(ctx context.Context, script string) (string, string, error) {
		return monitor.RunScript(ctx, ordinary, script)
	}, selected)
	if ok || err != monitor.ErrBaoTaNginxUnknown {
		t.Fatal("ordinary permission control did not report unknown for the same BaoTa master")
	}
	t.Log("ordinary account: same BaoTa master remains unverified")
	if err := tt.Click(locales.SiteReadonlyPID(selected.PID)); err != nil {
		t.Fatal("could not select the live BaoTa master")
	}
	systemClick(t, tt, locales.SiteBaoTaCheck())
	platform.until(t, "real BaoTa ownership check", func() bool { return page.readOnlyView.baotaChecked })
	if !page.readOnlyView.baotaConfirmed || !tt.HasText(locales.SiteBaoTaVerified()) {
		t.Fatal("the live BaoTa master did not pass desktop verification")
	}
	systemType(t, tt, locales.SiteBaoTaAddress(), lab.PanelURL)
	if err := tt.Click(locales.SiteBaoTaOpen()); err != nil {
		t.Fatal("could not open the verified panel from the desktop")
	}
	var loaded bool
	platform.until(t, "native login form in Chromium through the desktop SSH browser", func() bool {
		select {
		case loaded = <-finished:
			return true
		default:
			return state.issue != nil
		}
	})
	if !loaded {
		t.Fatal("Chromium did not load the authentic BaoTa login form through SSH")
	}
	platform.until(t, "isolated browser process and proxy cleanup", func() bool { return state.run == nil && !state.starting })
	if len(privilege) != 0 {
		t.Fatal("desktop verification unexpectedly requested elevation")
	}
}

type siteBaoTaLiveBrowser struct {
	desktopBrowserCommand
	dom      *bytes.Buffer
	finished chan<- bool
}

func (p siteBaoTaLiveBrowser) Wait() error {
	err := p.desktopBrowserCommand.Wait()
	p.finished <- err == nil && bytes.Contains(p.dom.Bytes(), []byte("宝塔")) && bytes.Contains(p.dom.Bytes(), []byte(`type="password"`))
	return err
}
