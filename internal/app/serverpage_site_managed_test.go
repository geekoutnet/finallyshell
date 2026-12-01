package app

import (
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestSiteManagedViewDoesNotPresentUnverifiedRemoteBinding(t *testing.T) {
	op, req := managedOpsFixture(t)
	binding := &monitor.NginxDockerBinding{EngineID: req.EngineID, DeploymentID: req.DeploymentID}
	got := managedSiteOverview(t.Context(), op, monitor.NginxDockerOverview{
		Code: "ok", EngineID: req.EngineID, Binding: binding, Version: "1.30.8", CanRollback: true,
	})
	if got.Code != "unowned" || got.Binding != nil || got.Version != "" || got.CanRollback {
		t.Fatalf("unverified deployment was presented as managed: %+v", got)
	}
}

type siteManagedTestConn struct{ ssh.Conn }

func (siteManagedTestConn) User() string { return "operator" }

func TestSiteManagedViewCannotReviveAfterLock(t *testing.T) {
	a, _, s, _ := siteSelectionFixture(t)
	s.client = &ssh.Client{Conn: siteManagedTestConn{}}
	s.sshPeer = sshx.PeerIdentity{Endpoint: "example.invalid:22", Fingerprint: "SHA256:synthetic"}
	boundTrialPresent(t, a, s, 0)
	s.server.sites.managed = true
	view := a.newSiteManagedView(s)
	if view == nil || !view.current(a) {
		t.Fatal("selected managed view is not current")
	}
	a.settings.LockEnabled = true
	a.LockNow()
	a.unlockApp()
	if view.current(a) || view.ctx.Err() == nil {
		t.Fatal("old view survived lock and unlock")
	}
}

func TestSiteManagedInstallReviewBilingual(t *testing.T) {
	for _, tc := range []struct{ lang, install, warning string }{
		{"en", "Install managed Nginx", "This address can be reached outside the host if its network permits it."},
		{"zh-Hans", "安装自管 Nginx", "如果网络允许，其他主机可以访问此地址。"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			a, platform, s, _ := siteSelectionFixture(t)
			platform.SetLocale(tc.lang)
			s.client = &ssh.Client{Conn: siteManagedTestConn{}}
			s.sshPeer = sshx.PeerIdentity{Endpoint: "example.invalid:22", Fingerprint: "SHA256:synthetic"}
			boundTrialPresent(t, a, s, 0)
			s.server.sites.managed = true
			v := a.newSiteManagedView(s)
			v.status = monitor.NginxDockerOverview{Code: "not_installed", Generation: 1, EngineID: "engine-1", Architecture: "amd64",
				ServerTime: time.Now().Unix(), SampledAt: time.Now()}
			v.bind = "192.0.2.2:18080"
			tt := ui.NewTester(func(c *ui.Context) {
				useTheme(c)
				a.siteManagedSection(c, s)
			}, 1000, 470)
			tt.SetLocale(tc.lang)
			if err := tt.Click(tc.install); err != nil || v.confirm == nil || v.busy {
				t.Fatalf("first install click did not open a non-dispatching review: %v", err)
			}
			tt.Frame()
			siteReadonlyRequireText(t, tt, v.bind, v.peer.Endpoint, tc.warning)
			saveShot(t, tt, "nginx-managed-install-"+tc.lang+".png")
		})
	}
}
