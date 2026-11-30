package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestDockerCtrListAnnotations(t *testing.T) {
	a, _, tt, _, calls := ctrTestApp(t, true)
	s := a.sessions[0]
	a.saveHosts = config.SaveHosts
	rowMenu(t, tt, "shop-web-1", locales.DockerCtrLEditNote())
	a.ctrDlg.note.value = "primary storefront"
	clickButton(t, tt, locales.Cancel())
	if len(s.Host.DockerNotes) != 0 {
		t.Fatal("cancel saved the note")
	}
	rowMenu(t, tt, "shop-web-1", locales.DockerCtrLEditNote())
	a.ctrDlg.note.value = "primary storefront"
	clickButton(t, tt, locales.Save())
	rowMenu(t, tt, "shop-web-1", locales.DockerCtrLPin())
	if got := dockerContainer(s, s.docker.containers.visible[0]); got == nil || got.Name != "shop-web-1" {
		t.Fatal("pin did not move container to the front of its project")
	}
	saved, err := config.LoadHosts()
	if err != nil || saved.Host(s.Host.ID).DockerNotes["shop-web-1"] != "primary storefront" || !slices.Equal(saved.Host(s.Host.ID).DockerPinned, []string{"shop-web-1"}) {
		t.Fatalf("host annotations not saved: %v", err)
	}
	clickNamed(t, tt, locales.DockerFilter())
	tt.Type("storefront")
	tt.Frame()
	if len(s.docker.containers.visible) != 1 || tt.HasText("gitea") {
		t.Fatal("note search did not filter other containers")
	}
	clickNamed(t, tt, locales.DockerCtrLColumns())
	chooseDockerAction(t, tt, locales.DockerColMemory())
	if !config.LoadSettings().DockerCtrHidden.Has("mem") {
		t.Fatal("hidden column not saved")
	}
	if _, ok := tt.Access(locales.DockerSortBy(locales.DockerColMemory())); ok {
		t.Fatal("memory column still visible")
	}
	a.updateCtrAnnotationNames(s, []string{"shop-web-1"}, "shop-web-2")
	if s.Host.DockerNotes["shop-web-2"] != "primary storefront" || !slices.Equal(s.Host.DockerPinned, []string{"shop-web-2"}) {
		t.Fatal("annotations did not follow the container name")
	}
	a.updateCtrAnnotationNames(s, []string{"shop-web-2"}, "")
	if len(s.Host.DockerNotes) != 0 || len(s.Host.DockerPinned) != 0 {
		t.Fatal("annotations survived container removal")
	}
	ctrNothingRan(t, calls)
}

func TestDockerCtrListStateAndCreated(t *testing.T) {
	a, _, tt, _, _ := ctrTestApp(t, true)
	s := a.sessions[0]
	page := &s.docker.containers
	s.overview.docker.d.Containers[6].Created = s.overview.docker.d.Containers[4].Created.Add(-time.Minute)
	clickNamed(t, tt, locales.DockerCtrLState())
	clickNamed(t, tt, locales.DockerPaused())
	if page.statusFilter != 2 || !slices.Equal(ctrTargetNames(s, page.visible), []string{"cache"}) {
		t.Fatalf("paused filter: %d, %v", page.statusFilter, ctrTargetNames(s, page.visible))
	}
	clickNamed(t, tt, locales.DockerCtrLState())
	clickNamed(t, tt, locales.DockerCtrLStopped())
	if page.statusFilter != 3 || !slices.Equal(ctrTargetNames(s, page.visible), []string{"report-worker", "worker-backup"}) {
		t.Fatalf("stopped filter: %d, %v", page.statusFilter, ctrTargetNames(s, page.visible))
	}
	clickNamed(t, tt, locales.DockerCtrLState())
	clickNamed(t, tt, locales.DockerCtrLAll())
	clickNamed(t, tt, locales.DockerGroupByProject())
	clickNamed(t, tt, locales.DockerSortBy(locales.DockerCtrLCreated()))
	if page.sortBy != ctrSortCreated || page.desc || dockerContainer(s, page.visible[0]).Name != "report-worker" {
		t.Fatalf("newest first: %d, %v", page.sortBy, ctrTargetNames(s, page.visible))
	}
	clickNamed(t, tt, locales.DockerSortBy(locales.DockerCtrLCreated()))
	if !page.desc || dockerContainer(s, page.visible[0]).Name != "gitea" {
		t.Fatalf("oldest first: %v", ctrTargetNames(s, page.visible))
	}
}

func TestDockerCtrListSampling(t *testing.T) {
	a, p, tt, fd := dockerPageApp(t, ctrDemo())
	s := a.sessions[0]
	state := &s.overview.docker
	ids := []string{state.d.Containers[0].ID, state.d.Containers[1].ID, state.d.Containers[2].ID, state.d.Containers[3].ID}
	calls := make(chan string, 10)
	first := true
	var mu sync.Mutex
	canceled := make(chan struct{})
	state.run = func(ctx context.Context, _ *ssh.Client, script string, _ func(string)) (string, error) {
		calls <- script
		mu.Lock()
		sample := first
		first = false
		mu.Unlock()
		if sample {
			return `{"Name":"gitea","CPUPerc":"27.0%","MemUsage":"2MiB / 4MiB","MemPerc":"50%"}`, nil
		}
		<-ctx.Done()
		close(canceled)
		return "", ctx.Err()
	}
	a.openPanelTab(s, tabDocker)
	tt.Frame()
	p.until(t, "list CPU sample", func() bool { return state.d.Containers[3].Stats.CPU == 27 })
	want, _ := monitor.CmdOf(&state.d).CtrStatsScript(ids...)
	if got := <-calls; got != want {
		t.Fatalf("list stats = %q, want %q", got, want)
	}
	s.docker.containers.poll.pollNow()
	if got := <-calls; got != want {
		t.Fatalf("list stats = %q, want %q", got, want)
	}
	s.docker.section = dockerSecApps
	tt.Frame()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("hidden container polling did not cancel")
	}
	select {
	case <-fd.reads:
		t.Fatal("list sampling ran a full engine read")
	default:
	}
}

func TestDockerCtrListTopAndInspect(t *testing.T) {
	a, p, tt, _, calls := ctrTestApp(t, true)
	s := a.sessions[0]
	ct := &s.overview.docker.d.Containers[3]
	rowMenu(t, tt, "gitea", locales.DockerCtrLInspect())
	if text := ctrInspectText(ct.Inspect, false); strings.Contains(text, "sample-secret") || !strings.Contains(text, secretMask) {
		t.Fatal("inspect revealed a masked environment value")
	}
	clickNamed(t, tt, locales.DockerShowValues())
	if !tt.HasText("sample-secret") {
		t.Fatal("inspect could not show the environment value")
	}
	clickButton(t, tt, locales.Close())
	rowMenu(t, tt, "gitea", locales.DockerCtrLProcesses())
	call := waitDockerAction(t, calls, "'top' '"+ct.ID+"' '-eo' 'pid,user,pcpu,pmem,etime,args'")
	call.reply <- "PID USER %CPU %MEM ELAPSED COMMAND\n43 root 0.2 2.5 00:21 /usr/bin/gitea web"
	p.until(t, "container process", func() bool { return tt.HasText("/usr/bin/gitea web") })
	clickButton(t, tt, locales.Refresh())
	call = waitDockerAction(t, calls, "'top'")
	call.reply <- "engine refused"
	p.until(t, "top error", func() bool { return tt.HasText("engine refused") })
}

func TestDockerCtrLogRangeAndDownload(t *testing.T) {
	a, p, tt, _, calls := actionDockerApp(t)
	s := a.sessions[0]
	s.overview.docker.d.Tool = "podman"
	ct := &s.overview.docker.d.Containers[3]
	rowMenu(t, tt, "gitea", locales.DockerLogs())
	call := waitDockerAction(t, calls, "'logs' '--tail' '200'")
	call.reply <- "preview"
	p.until(t, "log preview", func() bool { return tt.HasText("preview") })
	if !tt.HasText(locales.DockerCtrLLogDockerOnly()) || ctrClearLogReason(a.ctrDlg.logs.target) != locales.DockerCtrLLogDockerOnly() {
		t.Fatal("missing Podman reason")
	}
	clickNamed(t, tt, locales.DockerCtrLAll())
	wantTexts(t, tt, "all logs confirmation", locales.DockerCtrLAllWarning())
	clickButton(t, tt, locales.Cancel())
	ctrNothingRan(t, calls)
	clickNamed(t, tt, locales.DockerCtrLAll())
	clickButton(t, tt, locales.DockerCtrLAll())
	call = waitDockerAction(t, calls, "'logs' '--timestamps' '--tail' '200' '--' '"+ct.ID+"'")
	call.reply <- "all preview"
	p.until(t, "all log preview", func() bool { return tt.HasText("all preview") })
	path := filepath.Join(t.TempDir(), "logs.txt")
	p.pickSave(path, nil)
	clickButton(t, tt, locales.DockerCtrLDownload())
	call = waitDockerAction(t, calls, "'logs' '--timestamps' '--' '"+ct.ID+"'")
	call.progress("one\n")
	call.progress("two\n")
	call.reply <- "one\ntwo\n"
	p.until(t, "download finished", func() bool { return tt.HasText(locales.DockerCtrLDownloaded()) })
	if data, err := os.ReadFile(path); err != nil || string(data) != "one\ntwo\n" {
		t.Fatalf("streamed download = %q, %v", data, err)
	}
}

func TestDockerCtrLogManagerClear(t *testing.T) {
	a, p, tt, _, calls := ctrTestApp(t, true)
	s := a.sessions[0]
	ct := &s.overview.docker.d.Containers[3]
	ct.LogDriver = "json-file"
	s.overview.memory.privilegeRunner = func(ctx context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
		if request.Probe {
			return monitor.PrivilegeResult{Stdout: "root"}, nil
		}
		out, err := s.overview.docker.run(ctx, nil, request.Action, request.ReportProgress)
		return monitor.PrivilegeResult{Started: true, Stdout: out}, err
	}
	clickButton(t, tt, locales.DockerCtrLLogManager())
	call := waitDockerAction(t, calls, "stat -c %s")
	call.reply <- ct.ID + "\tjson-file\t1024\n"
	p.until(t, "log size", func() bool { return tt.HasText(dockerSize(1024)) })
	for _, name := range []string{"cache", "gitea"} {
		if name == "cache" {
			cache := &s.overview.docker.d.Containers[5]
			cache.LogDriver = "local"
			tt.Frame()
		}
		clickNamed(t, tt, locales.DockerMore(name))
		if name == "cache" {
			if err := tt.ChooseMenuItem(locales.DockerCtrLClear()); err == nil || !strings.Contains(err.Error(), "disabled") {
				t.Fatalf("clear should be disabled without json-file: %v; %v", err, tt.Menu())
			}
			cache := &s.overview.docker.d.Containers[5]
			if ctrClearLogReason(dockerRowTarget(s, cache)) != locales.DockerCtrLJSONOnly() {
				t.Fatal("missing json-file reason")
			}
			tt.Key(0, ui.KeyEscape)
			continue
		}
		chooseDockerAction(t, tt, locales.DockerCtrLClear())
	}
	wantTexts(t, tt, "clear confirmation", locales.DockerCtrLClearWarning(ct.Name))
	clickButton(t, tt, locales.Cancel())
	ctrNothingRan(t, calls)
	clickNamed(t, tt, locales.DockerMore("gitea"))
	chooseDockerAction(t, tt, locales.DockerCtrLClear())
	clickButton(t, tt, locales.DockerCtrLClear())
	call = waitDockerAction(t, calls, "truncate -s 0 -- \"$log\"")
	call.reply <- ""
	p.until(t, "clear finished", func() bool { return tt.HasText(locales.DockerActionDone()) })
	call = waitDockerAction(t, calls, "stat -c %s")
	call.reply <- ct.ID + "\tjson-file\t0\n"
	clickButton(t, tt, locales.Close())
	p.until(t, "size refreshed", func() bool { return tt.HasText(dockerSize(0)) })
}

func TestCtrLogDateAndTransferFailure(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 8, 12, 0, 0, 0, loc)
	d := dockerLogsDialog{rangeMode: ctrLogCustom, startDate: "2026-03-08", endDate: "2026-03-08"}
	start, end, valid := d.logRange(now)
	if !valid || end-start != 23*60*60 {
		t.Fatalf("daylight-saving date interval = %v (%d seconds)", valid, end-start)
	}
	d.endDate = "2026-03-09"
	if _, _, valid := d.logRange(now); valid {
		t.Fatal("accepted future date")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "log.txt")
	if err := os.WriteFile(path, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveCtrLogStream(t.Context(), path, func(report func(string)) (string, error) {
		report("incomplete")
		return "denied", errors.New("failed")
	}); err == nil {
		t.Fatal("failed download reported success")
	}
	b, _ := os.ReadFile(path)
	files, _ := os.ReadDir(dir)
	if string(b) != "previous" || len(files) != 1 {
		t.Fatal("failed download overwrote the original or left a partial file")
	}
}

func TestDockerCtrListScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR not set")
	}
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p, tt, _, _ := ctrTestApp(t, true)
			p.SetLocale(lang)
			s := a.sessions[0]
			ct := &s.overview.docker.d.Containers[3]
			ct.LogDriver = "json-file"
			s.Host.DockerPinned = []string{ct.Name}
			s.Host.DockerNotes = map[string]string{ct.Name: "Git 服务 · Git service"}
			target := dockerRowTarget(s, ct)
			for _, size := range []struct {
				name string
				w, h int
			}{{"1280x820", 1280, 820}, {"900x600", 900, 600}} {
				tt.SetSize(size.w, size.h)
				for _, style := range []string{"light", "dark"} {
					tt.SetDark(style == "dark")
					shot := func(scene string) {
						tt.Frame()
						tt.Frame()
						saveShot(t, tt, "ctra-"+scene+"-"+size.name+"-"+style+"-"+lang+".png")
					}
					a.ctrDlg = nil
					shot("list")
					d := &dockerLogsDialog{target: target, tail: "200", rangeMode: ctrLogCustom, startDate: "2026-11-23", endDate: "2026-11-28",
						output: "2026-11-24T12:00:00Z Listening on port 3000\n2026-11-24T12:00:01Z Repository index ready\n",
						size:   &ctrLogInventory{rows: map[string]monitor.CtrLogSize{ct.ID: {Known: true, Bytes: 742609}}}}
					a.ctrDlg = &containerDialog{s: s, logs: d}
					shot("logs")
					d.clear = true
					shot("clear")
					mgr := &ctrLogManager{target: target, sort: 1}
					mgr.data.rows = d.size.rows
					a.ctrDlg = &containerDialog{s: s, logManager: mgr}
					shot("log-manager")
					a.ctrDlg = &containerDialog{s: s, id: ct.ID, inspect: true}
					shot("inspect")
					a.ctrDlg = &containerDialog{s: s, id: ct.ID, topOnly: true, top: ctrTopRead{started: true,
						rows: []monitor.CtrProcess{{PID: "43", User: "git", CPU: "0.2", Memory: "2.5", Elapsed: "00:21", Command: "/usr/bin/gitea web"}}}}
					shot("processes")
					a.ctrDlg = nil
					a.openCtrNote(s, ct)
					shot("note")
					series := &ctrStatSeries{}
					start := time.Now().Add(-time.Minute)
					for i := range 20 {
						sample := monitor.ContainerStats{CPU: float64(4 + i*7%17), MemUsed: uint64(19+i*13%8) << 20, MemLimit: 512 << 20,
							NetRx: uint64(i*i*6553) + 1<<22, NetTx: uint64(i*i*i*512) + 1<<18, BlockRead: uint64(i*i) << 13, BlockWrite: uint64(i*i*i) << 7, PIDs: 4}
						series.append(sample, start.Add(time.Duration(i)*3*time.Second))
						series.cache = ctrAddPoint(series.cache, float64((4+i*11%5)<<20))
					}
					a.setCtrModal(&ctrModal{target: target, stats: &ctrStats{ids: []string{ct.ID}, cache: true, next: time.Now().Add(time.Hour), series: map[string]*ctrStatSeries{ct.ID: series}}})
					shot("stats")
				}
			}
		})
	}
}
