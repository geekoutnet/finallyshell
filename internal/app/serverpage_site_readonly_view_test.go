package app

import (
	"testing"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

var siteReadonlyTestLanguages = []struct {
	tag, title, readonly, candidates, unscanned, scanning, empty, incomplete string
	refresh, noSelection, selected, unbound, hint, hintNote, manualPath      string
	manualNote, previewButton, previewScope, previewPending, previewFailed   string
	back, hintUnchecked, hintPending, hintUnavailable                        string
}{
	{
		tag: "en", title: "Instances and configuration", readonly: "Read-only", candidates: "Master process candidates",
		unscanned: "Instances haven't been scanned yet.", scanning: "Scanning for master processes…",
		empty: "No Nginx master processes visible to this SSH session.", incomplete: "Scan incomplete. Some processes may be missing.",
		refresh: "Refresh instances", noSelection: "No instance selected", selected: "Selected instance · PID 1842",
		unbound: "Configuration not bound · Management unknown", hint: "Candidate disk path",
		hintNote:   "From the current systemd service declaration. Not verified for this startup. Not read automatically.",
		manualPath: "Absolute file path", manualNote: "Independent of the selected instance. Uses this SSH session's permissions without elevation.",
		previewButton: "Read-only preview", previewScope: "Disk file preview · Single file · Includes not expanded",
		previewPending: "Reading the requested file…", previewFailed: "Could not preview the requested file.",
		back: "Back", hintUnchecked: "The current service declaration has not been checked.",
		hintPending: "Checking the current service declaration…", hintUnavailable: "No absolute config path was verified in the current service declaration.",
	},
	{
		tag: "zh-Hans", title: "实例与配置", readonly: "只读", candidates: "主进程候选",
		unscanned: "尚未扫描实例。", scanning: "正在扫描主进程…",
		empty: "当前 SSH 会话未发现可见的 Nginx 主进程。", incomplete: "扫描不完整，部分进程可能未列出。",
		refresh: "刷新实例", noSelection: "未选择实例", selected: "所选实例 · PID 1842",
		unbound: "配置未绑定 · 管理归属未知", hint: "候选磁盘路径",
		hintNote:   "来自当前 systemd 服务声明，未证实用于本次启动。不自动读取。",
		manualPath: "文件绝对路径", manualNote: "独立浏览，不关联所选实例。按当前 SSH 会话权限读取，不提权。",
		previewButton: "只读预览", previewScope: "磁盘文件预览 · 仅当前文件 · 未展开包含项",
		previewPending: "正在读取所请求的文件…", previewFailed: "无法预览所请求的文件。",
		back: "返回", hintUnchecked: "尚未查询当前服务声明。",
		hintPending: "正在查询当前服务声明…", hintUnavailable: "未能从当前服务声明确认配置文件的绝对路径。",
	},
}

func newSiteReadonlyTester(t *testing.T, lang string, model *siteReadonlyModel) *ui.Tester {
	t.Helper()
	platform := newFakePlatform(t)
	platform.SetLocale(lang)
	tt := ui.NewTester(func(c *ui.Context) {
		useTheme(c)
		siteReadonlyView(c, *model)
	}, 1140, 560)
	tt.SetLocale(lang)
	return tt
}

func siteReadonlyRequireText(t *testing.T, tt *ui.Tester, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !tt.HasText(text) {
			t.Errorf("missing %q; found %q", text, tt.Texts())
		}
	}
}

func TestSiteReadonlyViewStartupWitnessIsHistorical(t *testing.T) {
	const actual = "/synthetic/history/nginx.conf"
	const current = "/synthetic/declared/nginx.conf"
	const observed = "2026-11-30 12:30:00 UTC"
	for _, tc := range []struct{ lang, title, note, unbound string }{
		{"en", "Historical startup evidence", "Does not prove the current execution generation or loaded configuration. This does not enable changes.", "Configuration not bound · Management unknown"},
		{"zh-Hans", "历史启动见证", "不证明当前执行代或已加载的配置，不开放修改。", "配置未绑定 · 管理归属未知"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			a := monitor.NginxProcess{PID: 1842, StartTicks: 17, Executable: "/synthetic/nginx", MountNamespace: "mnt:[17]"}
			b := monitor.NginxProcess{PID: 2976, StartTicks: 19, Executable: "/synthetic/other/nginx", MountNamespace: "mnt:[17]"}
			model := siteReadonlyModel{Scan: siteReadonlyComplete, Processes: []monitor.NginxProcess{a, b}, Selected: a,
				CandidateFor: a, CandidatePath: current, HistoricalFor: a, HistoricalPath: actual, HistoricalTime: observed}
			tt := newSiteReadonlyTester(t, tc.lang, &model)
			siteReadonlyRequireText(t, tt, tc.title, tc.note, tc.unbound, current, actual, observed)
			saveShot(t, tt, "nginx-startup-history-"+tc.lang+".png")
			model.Selected = b
			tt.Frame()
			if tt.HasText(actual) || tt.HasText(observed) {
				t.Fatal("another instance received the historical evidence")
			}
		})
	}
}

func TestSiteReadonlyViewScanStates(t *testing.T) {
	for _, lang := range siteReadonlyTestLanguages {
		t.Run(lang.tag, func(t *testing.T) {
			model := siteReadonlyModel{}
			refreshes := 0
			model.OnRefresh = func() { refreshes++ }
			tt := newSiteReadonlyTester(t, lang.tag, &model)
			siteReadonlyRequireText(t, tt, lang.title, lang.readonly, lang.candidates, lang.noSelection)
			for _, state := range []struct {
				scan siteReadonlyScanState
				text string
			}{
				{siteReadonlyUnscanned, lang.unscanned}, {siteReadonlyScanning, lang.scanning},
				{siteReadonlyComplete, lang.empty}, {siteReadonlyIncomplete, lang.incomplete},
			} {
				model.Scan = state.scan
				tt.Frame()
				siteReadonlyRequireText(t, tt, state.text)
				for _, other := range []string{lang.unscanned, lang.scanning, lang.empty, lang.incomplete} {
					if other != state.text && tt.HasText(other) {
						t.Errorf("state %v shows contradictory text %q", state.scan, other)
					}
				}
				if button, ok := tt.AccessByRole(ui.RoleButton, lang.refresh); !ok || button.Disabled != (state.scan == siteReadonlyScanning) {
					t.Errorf("refresh availability for state %v: %+v (found %t)", state.scan, button, ok)
				}
			}
			model.Processes = []monitor.NginxProcess{{PID: 1842, Executable: "/synthetic/nginx"}}
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.incomplete, "PID 1842")
			if refreshes != 0 {
				t.Fatal("rendering scheduled a scan")
			}
			if err := tt.Click(lang.refresh); err != nil || refreshes != 1 {
				t.Fatalf("click refresh: %v; callbacks = %d", err, refreshes)
			}
			if tt.HasText(lang.back) {
				t.Fatal("standalone view shows a navigation control")
			}
			backs := 0
			model.OnBack = func() { backs++ }
			tt.Frame()
			if backs != 0 {
				t.Fatal("rendering invoked the optional back callback")
			}
			if err := tt.Click(lang.back); err != nil || backs != 1 {
				t.Fatalf("click back: %v; callbacks = %d", err, backs)
			}
		})
	}
}

func TestSiteReadonlyViewExplicitSelectionAndManualPreview(t *testing.T) {
	const candidate = "/synthetic/nginx/nginx.conf"
	const manual = "/synthetic/manual/other.conf"
	const content = "worker_processes auto;\nevents { worker_connections 1024; }\nhttp { include /synthetic/conf.d/*.conf; }"
	for _, lang := range siteReadonlyTestLanguages {
		t.Run(lang.tag, func(t *testing.T) {
			first := monitor.NginxProcess{PID: 1842, StartTicks: 17, Executable: "/synthetic/sbin/nginx", MountNamespace: "mnt:[17]"}
			second := monitor.NginxProcess{PID: 2976, StartTicks: 25, Executable: "/synthetic/edge/sbin/nginx", MountNamespace: "mnt:[25]"}
			model := siteReadonlyModel{Scan: siteReadonlyComplete, Processes: []monitor.NginxProcess{first, second}}
			var selections, pathChanges int
			var requests []string
			model.OnRefresh = func() {}
			model.OnSelect = func(proc monitor.NginxProcess) { selections++; model.Selected = proc }
			model.OnManualPathChange = func(p string) { pathChanges++; model.ManualPath = p }
			model.OnPreview = func(p string) { requests = append(requests, p) }
			tt := newSiteReadonlyTester(t, lang.tag, &model)
			click := func(text string) {
				t.Helper()
				if err := tt.Click(text); err != nil {
					t.Fatal(err)
				}
			}
			siteReadonlyRequireText(t, tt, lang.noSelection, lang.manualNote, "PID 1842", "PID 2976")
			if selections != 0 || tt.HasText(candidate) {
				t.Fatal("rendering auto-selected an instance or showed its hint")
			}
			click("PID 1842")
			if selections != 1 || model.Selected != first {
				t.Fatalf("selection callback: %d, %+v", selections, model.Selected)
			}
			siteReadonlyRequireText(t, tt, lang.selected, lang.unbound, lang.hint, lang.hintUnchecked)
			left, _ := tt.Find(lang.candidates)
			right, _ := tt.Find(lang.selected)
			if left.X >= right.X || left.Y < right.Y-2 || left.Y > right.Y+2 {
				t.Errorf("candidate and detail headings are not aligned: %+v / %+v", left, right)
			}
			model.CandidateFor = first
			model.CandidatePending = true
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.hintPending)
			model.CandidatePending, model.CandidateChecked = false, true
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.hintUnavailable)
			model.CandidatePath = candidate
			tt.Frame()
			siteReadonlyRequireText(t, tt, candidate, lang.hintNote)
			click(candidate)
			if fieldValue(t, tt, lang.manualPath) != "" || pathChanges != 0 || len(requests) != 0 {
				t.Fatal("rendering, selecting or clicking the candidate filled or read a path")
			}
			for _, path := range []string{"", "relative.conf"} {
				if path != "" {
					typeInto(t, tt, lang.manualPath, path)
				}
				if button, ok := tt.AccessByRole(ui.RoleButton, lang.previewButton); !ok || !button.Disabled {
					t.Fatalf("preview enabled for %q: %+v", path, button)
				}
			}
			typeInto(t, tt, lang.manualPath, manual)
			tt.Key(0, ui.KeyEnter)
			if len(requests) != 0 || model.ManualPath != manual || model.Selected != first {
				t.Fatal("editing the path read a file, lost input or changed the selected instance")
			}
			click(lang.previewButton)
			if len(requests) != 1 || requests[0] != manual {
				t.Fatalf("manual preview requests = %v", requests)
			}
			model.PreviewPending = true
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.previewPending)
			model.PreviewPending, model.PreviewFailed = false, true
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.previewFailed)
			model.PreviewFailed = false
			model.Preview = &siteReadonlyPreview{Path: manual, Text: content}
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.previewScope, manual)
			preview, ok := tt.AccessByRole(ui.RoleTextField, lang.previewScope)
			if !ok || !preview.ReadOnly || preview.Value != content {
				t.Fatalf("preview is not the requested read-only text: %+v (found %t)", preview, ok)
			}
			if preview.Bounds.X <= 0 || preview.Bounds.H <= 0 {
				t.Fatalf("preview is not visible: %+v", preview.Bounds)
			}
			saveShot(t, tt, "nginx-readonly-"+lang.tag+".png")
			tt.ClickAt(preview.Bounds.X+55, preview.Bounds.Y+12)
			tt.Type("would edit")
			if got := fieldValue(t, tt, lang.previewScope); got != content {
				t.Fatalf("preview was editable: %q", got)
			}
			for _, text := range []string{locales.Save(), locales.SiteEdit(), locales.SiteTest(), locales.SiteReload(), locales.SiteRestore(), locales.SiteOpenBrowser()} {
				if _, ok := tt.AccessByRole(ui.RoleButton, text); ok || tt.HasText(text) {
					t.Errorf("read-only view exposes an action %q", text)
				}
			}
			if _, ok := tt.AccessByRole(ui.RoleLink, ""); ok || len(tt.OpenedURLs()) != 0 {
				t.Error("read-only view exposes or opened an external link")
			}
			click("PID 2976")
			if model.Selected != second || len(requests) != 1 || fieldValue(t, tt, lang.manualPath) != manual || fieldValue(t, tt, lang.previewScope) != content {
				t.Fatal("instance selection changed the independent manual path or preview")
			}
			// Leave the first instance's hint snapshot in place after the click.
			assertHintUnchecked := func(stale string) {
				t.Helper()
				siteReadonlyRequireText(t, tt, locales.SiteReadonlySelectedInstance(second.PID), lang.hintUnchecked)
				if tt.HasText(stale) {
					t.Errorf("new selection displayed previous instance's hint state: %q", stale)
				}
			}
			assertHintUnchecked(candidate)
			model.CandidatePath = ""
			tt.Frame()
			assertHintUnchecked(lang.hintUnavailable)
			model.CandidatePending, model.CandidateChecked = true, false
			tt.Frame()
			assertHintUnchecked(lang.hintPending)
			model.CandidateFor, model.CandidatePath, model.CandidatePending = second, candidate, false
			tt.Frame()
			siteReadonlyRequireText(t, tt, candidate)
			model.Processes[1].StartTicks++
			tt.Frame()
			siteReadonlyRequireText(t, tt, lang.noSelection)
			if selections != 2 || tt.HasText(candidate) || fieldValue(t, tt, lang.previewScope) != content {
				t.Fatal("same-PID replacement inherited selection or affected manual browsing")
			}
			click("PID 2976")
			if model.Selected != model.Processes[1] {
				t.Fatal("same-PID replacement did not select the new identity")
			}
			assertHintUnchecked(candidate)
			model.Preview = &siteReadonlyPreview{Path: "/synthetic/manual/empty.conf"}
			tt.Frame()
			if view, ok := tt.AccessByRole(ui.RoleTextField, lang.previewScope); !ok || !view.ReadOnly || view.Value != "" || tt.HasText(manual) {
				t.Fatalf("preview did not replace the previous result with an empty file: %+v (found %t)", view, ok)
			}
		})
	}
}
