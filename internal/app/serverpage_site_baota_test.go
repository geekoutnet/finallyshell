package app

import (
	"testing"

	"finallyshell/internal/monitor"
	"github.com/egoist/mygo/ui"
)

func TestSiteReadonlyBaoTaControlBelongsToConfirmedProcess(t *testing.T) {
	for _, tc := range []struct{ lang, open, unknown string }{
		{"en", "Open BaoTa panel", "BaoTa installation could not be confirmed."},
		{"zh-Hans", "打开宝塔面板", "无法确认此实例由宝塔安装。"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			p := monitor.NginxProcess{PID: 1801, StartTicks: 41, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[11]"}
			q := monitor.NginxProcess{PID: 1828, StartTicks: 42, Executable: p.Executable, MountNamespace: "mnt:[12]"}
			opened := ""
			model := siteReadonlyModel{Processes: []monitor.NginxProcess{p, q}, Selected: p,
				BaoTaFor: p, BaoTaChecked: true, BaoTaConfirmed: true,
				OnOpenBaoTa: func(address string) { opened = address }, OnBaoTaAddress: func(string) {}}
			tt := newSiteReadonlyTester(t, tc.lang, &model)
			if button, ok := tt.AccessByRole(ui.RoleButton, tc.open); !ok || !button.Disabled {
				t.Fatalf("empty address can be opened: %+v", button)
			}
			model.BaoTaAddress = "https://operator:secret@panel.test/hello"
			tt.Frame()
			if button, ok := tt.AccessByRole(ui.RoleButton, tc.open); !ok || !button.Disabled {
				t.Fatalf("URL userinfo can be opened: %+v", button)
			}
			model.BaoTaAddress = "https://127.0.0.1:19118/entry"
			tt.Frame()
			if err := tt.Click(tc.open); err != nil || opened != model.BaoTaAddress {
				t.Fatalf("open verified selection: %v, %q", err, opened)
			}
			saveShot(t, tt, "nginx-baota-entry-"+tc.lang+".png")
			model.Selected = q
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, tc.open); ok {
				t.Fatal("old selection's positive evidence was reused")
			}
			model.BaoTaFor, model.BaoTaConfirmed = q, false
			tt.Frame()
			siteReadonlyRequireText(t, tt, tc.unknown)
		})
	}
}
