package app

import (
	"slices"
	"strings"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// iconIn reports where the icon id is in h: its folder, "" on the desktop,
// and whether it is there at all.
func iconIn(a *App, s *Session, id string) (string, bool) {
	h := a.desktopHost(s)
	for _, icon := range a.desktopHostIcons(s, h) {
		if icon.App == id {
			return icon.Folder, true
		}
	}
	return "", false
}

func TestDesktopDefaultLayoutGroups(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	h := a.desktopHost(s)
	if h.HasOwnLayout() || a.desktopOwnLayout(s) {
		t.Fatal("a new host has a layout of its own")
	}
	for _, id := range desktopTopApps {
		if folder, ok := iconIn(a, s, string(id)); desktopAppByID(id) != nil && (!ok || folder != "") {
			t.Errorf("%s: folder %q, shown %v", id, folder, ok)
		}
	}
	for id, want := range map[string]string{"srv-docker": "preset-apps", "srv-firewall": "preset-network", "srv-logs": "preset-system", "srv-transfers": "preset-transfer", string(appSettings): "preset-system"} {
		if folder, _ := iconIn(a, s, id); folder != want {
			t.Errorf("%s in %q, want %q", id, folder, want)
		}
	}
	if got := desktopHostFolders(h); len(got) != len(desktopPresetFolders) || got[0].Name != locales.DesktopFolderSystem() {
		t.Fatalf("folders %+v", got)
	}
	// Every app shown by default is on the desktop or in a folder there.
	for _, app := range desktopAppsFor(s) {
		if _, ok := iconIn(a, s, string(app.id)); app.onDesktop && !ok {
			t.Errorf("%s missing", app.id)
		}
	}
	// The folder opens with its apps, read from the default layout.
	a.desktopOpenIcon(a.desktopOf(s), s, desktopFolderPrefix+"preset-apps")
	tt.Frame()
	if !tt.HasText(locales.DesktopFolderApps()) || !tt.HasText(desktopAppByID("srv-docker").name()) {
		t.Fatal("the preset folder opened empty")
	}
}

func TestDesktopSharedAndOwnLayouts(t *testing.T) {
	a, _, _, s := desktopShellTestApp(t)
	other := demoSession(a, "db-2", "10.0.0.22")
	// A host without a layout of its own changes the shared one.
	d := a.desktopOf(s)
	folder := a.desktopNewFolder(d, s)
	d.shell.rename = ""
	if _, ok := desktopIconFolder(a.desktopHost(other), folder); !ok {
		t.Fatal("a folder made on one host is not on the others sharing the layout")
	}
	if a.desktopPreferences().Hosts[s.Host.ID].HasOwnLayout() {
		t.Fatal("changing the shared layout gave the host one of its own")
	}
	// Its own layout starts as a copy, then goes its own way.
	a.desktopUseOwnLayout(s)
	if !a.desktopOwnLayout(s) || a.desktopOwnLayout(other) {
		t.Fatal("own layout")
	}
	if _, ok := desktopIconFolder(a.desktopHost(s), folder); !ok {
		t.Fatal("the own layout did not start from the shared one")
	}
	a.desktopFlatten(s)
	if len(a.desktopHost(s).Folders) != 0 || len(a.desktopHost(other).Folders) == 0 {
		t.Fatal("flattening one host's own layout changed the shared one")
	}
	a.desktopOrganize(other)
	if len(a.desktopHost(s).Folders) != 0 {
		t.Fatal("tidying the shared layout changed a host's own")
	}
	// Making it the shared layout: the others get it, it keeps its own.
	a.desktopAddShortcut(s, "/var/log")
	a.desktopMakeShared(s)
	if len(a.desktopHost(other).Folders) != 0 {
		t.Fatal("the shared layout is not the host's")
	}
	if _, ok := iconIn(a, other, "path:/var/log"); ok {
		t.Fatal("a shortcut to a host's path went to the shared layout")
	}
	// Back to the shared layout: its own is dropped.
	a.desktopUseSharedLayout(s)
	if a.desktopOwnLayout(s) {
		t.Fatal("still its own layout")
	}
	if _, ok := iconIn(a, s, "path:/var/log"); ok {
		t.Fatal("the dropped layout's shortcut is still shown")
	}
	// Resetting the shared layout brings back the default.
	a.desktopResetLayout(other)
	if _, ok := a.desktopPreferences().Hosts[config.DesktopSharedLayout]; ok {
		t.Fatal("the reset shared layout is still saved")
	}
	if folder, _ := iconIn(a, s, "srv-docker"); folder != "preset-apps" {
		t.Fatalf("reset: docker in %q", folder)
	}
	// Resetting a host's own layout keeps it its own.
	a.desktopUseOwnLayout(s)
	a.desktopFlatten(s)
	a.desktopResetLayout(s)
	if !a.desktopOwnLayout(s) || len(a.desktopHost(s).Folders) != len(desktopPresetFolders) {
		t.Fatalf("reset own layout: own %v, folders %+v", a.desktopOwnLayout(s), a.desktopHost(s).Folders)
	}
}

func TestDesktopShortcutGivesOwnLayout(t *testing.T) {
	a, _, _, s := desktopShellTestApp(t)
	other := demoSession(a, "db-2", "10.0.0.22")
	a.desktopAddShortcut(s, "/srv/www")
	if !a.desktopOwnLayout(s) {
		t.Fatal("a shortcut to a path did not give the host its own layout")
	}
	if _, ok := iconIn(a, s, "path:/srv/www"); !ok {
		t.Fatal("shortcut missing")
	}
	if _, ok := iconIn(a, other, "path:/srv/www"); ok {
		t.Fatal("shortcut shown on another host")
	}
	if folder, _ := iconIn(a, s, "srv-docker"); folder != "preset-apps" {
		t.Fatal("the own layout lost the shared one's folders")
	}
	if !slices.Contains(a.notices, locales.DesktopShellOwnLayoutNotice()) {
		t.Fatal("no notice")
	}
}

func TestDesktopFlattenAndOrganize(t *testing.T) {
	a, _, _, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	mine := a.desktopNewFolder(d, s)
	d.shell.rename = ""
	a.desktopMoveIcons(s, []string{"srv-docker"}, mine)
	a.desktopFlatten(s)
	h := a.desktopHost(s)
	if len(h.Folders) != 0 {
		t.Fatalf("folders left: %+v", h.Folders)
	}
	for _, app := range desktopAppsFor(s) {
		if folder, ok := iconIn(a, s, string(app.id)); !ok || folder != "" {
			t.Fatalf("%s not on the desktop", app.id)
		}
	}
	// Tidying up brings the preset folders back.
	a.desktopOrganize(s)
	if folder, _ := iconIn(a, s, "srv-docker"); folder != "preset-apps" {
		t.Fatalf("docker in %q", folder)
	}
	if folder, _ := iconIn(a, s, string(appTerminal)); folder != "" {
		t.Fatal("the terminal left the desktop")
	}
	// Tidied up after showing them all, the desktop reads as the default
	// one: its apps first, then the folders.
	d.shell.folder = ""
	g := desktopMakeGrid(d.area, "")
	cells := map[string][2]int{}
	for _, cell := range g.layout(s, a.desktopHost(s), a.desktopHostIcons(s, a.desktopHost(s))) {
		cells[cell.icon.App] = [2]int{cell.icon.Col, cell.icon.Row}
	}
	if cells[string(appThisPC)] != [2]int{0, 0} {
		t.Fatalf("This PC at %v, the first cell is %v", cells[string(appThisPC)], cells)
	}
	if first, folder := cells[string(appAppCenter)], cells[desktopFolderPrefix+"preset-system"]; folder[0]*g.rows+folder[1] < first[0]*g.rows+first[1] {
		t.Fatalf("a folder (%v) before the desktop's apps (%v)", folder, first)
	}
	// An app in a folder of the user's own stays there.
	mine = a.desktopNewFolder(d, s)
	d.shell.rename = ""
	a.desktopMoveIcons(s, []string{"srv-docker", "srv-db"}, mine)
	a.desktopOrganize(s)
	if folder, _ := iconIn(a, s, "srv-docker"); folder != mine {
		t.Fatal("tidying moved an app out of the user's folder")
	}
	if _, ok := iconIn(a, s, desktopFolderPrefix+mine); !ok {
		t.Fatal("tidying dropped the user's folder")
	}
	// Each folder has one icon on the desktop.
	count := map[string]int{}
	for _, icon := range a.desktopHostIcons(s, a.desktopHost(s)) {
		if strings.HasPrefix(icon.App, desktopFolderPrefix) {
			count[icon.App]++
		}
	}
	for id, n := range count {
		if n != 1 {
			t.Fatalf("%s shown %d times", id, n)
		}
	}
}

func TestDesktopMoveMenu(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	a.desktopFlatten(s)
	tt.Frame()
	// Two selected icons move together through the menu.
	first, second := "srv-docker", "srv-db"
	pt := desktopShellIconPoint(t, a, s, first)
	x, y := desktopShellPoint(d, pt)
	tt.ClickAt(x, y)
	q := desktopShellIconPoint(t, a, s, second)
	qx, qy := desktopShellPoint(d, q)
	tt.ClickAtWith(ui.Ctrl, qx, qy)
	if !d.shell.selection[first] || !d.shell.selection[second] {
		t.Fatalf("selection %v", d.shell.selection)
	}
	tt.RightClickAt(x, y)
	desktopShellMenu(t, tt, locales.DesktopShellMoveToFolder(), locales.NewFolder())
	folder := d.shell.rename
	d.shell.rename = ""
	if folder == "" {
		t.Fatal("no new folder")
	}
	for _, id := range []string{first, second} {
		if got, _ := iconIn(a, s, id); got != folder {
			t.Fatalf("%s in %q, want %q", id, got, folder)
		}
	}
	// And out of it again, from inside the folder.
	a.desktopOpenIcon(d, s, desktopFolderPrefix+folder)
	tt.Frame()
	var inside bool
	for _, icon := range a.desktopHostIcons(s, a.desktopHost(s)) {
		inside = inside || icon.App == first && icon.Folder == folder
	}
	if !inside {
		t.Fatal("bad folder")
	}
	m := a.desktopIconsOf(d, s, first)
	if len(m) != 1 || m[0] != first {
		t.Fatalf("icons of an unselected icon: %v", m)
	}
	a.desktopMoveIcons(s, m, "")
	if got, _ := iconIn(a, s, first); got != "" {
		t.Fatal("moving out failed")
	}
}

func TestDesktopEntryMode(t *testing.T) {
	a, _, tt, s := desktopTestApp(t)
	// The default opens in the terminal.
	t2 := demoSession(a, "term", "10.0.0.31")
	a.active = slices.Index(a.sessions, t2)
	a.enterInitialMode(t2)
	if a.current() != t2 || a.desktopRowOf(t2) != nil {
		t.Fatal("the default entry mode opened the desktop")
	}
	// Desktop opens in the desktop.
	d2 := demoSession(a, "desk", "10.0.0.32")
	d2.Host.EntryMode = config.EntryDesktop
	a.active = slices.Index(a.sessions, d2)
	a.enterInitialMode(d2)
	if !a.current().isDesktopRow() || a.current().panelOf != d2 {
		t.Fatal("the desktop entry mode did not open the desktop")
	}
	// The mode used last: remembered as the user switches.
	l := demoSession(a, "last", "10.0.0.33")
	l.Host.EntryMode = config.EntryLast
	a.active = slices.Index(a.sessions, l)
	a.enterInitialMode(l)
	if a.current() != l {
		t.Fatal("nothing remembered yet, but the desktop opened")
	}
	a.openDesktop(l)
	tt.Frame()
	if got := a.desktopPreferences().Hosts[l.Host.ID].LastMode; got != desktopLastMode {
		t.Fatalf("last mode %q", got)
	}
	if got := config.LoadSettings().Desktop.Hosts[l.Host.ID].LastMode; got != desktopLastMode {
		t.Fatalf("last mode not saved: %q", got)
	}
	// A new session to it opens in the desktop, even in the background.
	again := newSession(l.Host)
	a.sessions = append(a.sessions, again)
	a.active = 0
	cur := a.current()
	a.enterInitialMode(again)
	if a.current() != cur || again.lastRow == nil || !again.lastRow.isDesktopRow() {
		t.Fatal("a background session did not keep its desktop for when it is selected")
	}
	// Back to the terminal is remembered too.
	a.active = slices.Index(a.sessions, l)
	tt.Frame()
	if got := a.desktopPreferences().Hosts[l.Host.ID].LastMode; got != "" {
		t.Fatalf("terminal not remembered: %q", got)
	}
	// A host in another mode never writes it.
	a.active = slices.Index(a.sessions, t2)
	tt.Frame()
	if _, ok := a.desktopPreferences().Hosts[t2.Host.ID]; ok {
		t.Fatal("a terminal host remembered its mode")
	}
	_ = s
}

func TestEditorEntryMode(t *testing.T) {
	a, p := testApp(t)
	saved := savedHosts(a)
	h := &config.Host{ID: config.NewHostID(), Name: "web", Addr: "10.0.0.5", User: "root", Auth: config.AuthAgent}
	a.hosts.Add(h)
	a.editConnection(h)
	tt := editorWindow(t, a, p)
	tt.SetSize(760, 1400) // the Advanced section in view, whatever the fonts' height
	tt.Frame()
	if !tt.HasText(locales.EditorEntryMode()) || !tt.HasText(locales.EditorEntryTerminal()) {
		t.Fatal("no entry mode, or not the terminal by default")
	}
	if err := tt.Click(locales.EditorEntryTerminal()); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.EditorEntryDesktop()); err != nil {
		t.Fatal(err)
	}
	if a.editor.entryMode != config.EntryDesktop {
		t.Fatalf("chose %q", a.editor.entryMode)
	}
	if err := tt.Click(locales.Ok()); err != nil {
		t.Fatal(err)
	}
	if h.EntryMode != config.EntryDesktop || !strings.Contains(string(*saved), `"entryMode":"desktop"`) {
		t.Fatalf("not saved: %q", h.EntryMode)
	}
	// Opening it again shows the mode chosen.
	a.editConnection(h)
	tt = editorWindow(t, a, p)
	if !tt.HasText(locales.EditorEntryDesktop()) {
		t.Fatal("the editor did not read the entry mode")
	}
}

func TestDesktopFolderPanelDragAndSize(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-system")
	tt.Frame()
	start := d.shell.folderRect
	if start.W == 0 {
		t.Fatal("the folder did not open")
	}
	// Its icons are the desktop's size: medium by default, all in view.
	g := desktopMakeGrid(d.area, "")
	cols := float32(desktopFolderCols(9))
	if want := cols*(g.spaceW+desktopFolderGap) - desktopFolderGap + 2*desktopFolderPad + desktopFolderScrollbar; cols != 6 || start.W != want {
		t.Fatalf("width %v, want %v for six medium icons a row", start.W, want)
	}
	// A folder of two icons is as wide as four, not narrow.
	if desktopFolderCols(2) != 4 {
		t.Fatalf("%d columns for two icons", desktopFolderCols(2))
	}
	// Drag it by its header.
	x, y := desktopShellPoint(d, ui.Point{X: start.X + 60, Y: start.Y + desktopFolderHeader/2})
	tt.Press(x, y)
	tt.Move(x-150, y-90)
	tt.Release(x-150, y-90)
	moved := d.shell.folderRect
	if moved.X != start.X-150 || moved.Y != start.Y-90 || d.shell.folder != "preset-system" {
		t.Fatalf("dragged from %+v to %+v", start, moved)
	}
	// Not past the desktop's edges.
	x, y = desktopShellPoint(d, ui.Point{X: moved.X + 60, Y: moved.Y + desktopFolderHeader/2})
	tt.Press(x, y)
	tt.Move(x-2000, y-2000)
	tt.Release(x-2000, y-2000)
	if r := d.shell.folderRect; r.X != 0 || r.Y != 0 {
		t.Fatalf("dragged off the desktop: %+v", r)
	}
	// It opens where it was left; another folder opens centered.
	d.shell.folder = ""
	tt.Frame()
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-system")
	tt.Frame()
	if r := d.shell.folderRect; r.X != 0 || r.Y != 0 {
		t.Fatalf("reopened at %+v", r)
	}
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()
	if r := d.shell.folderRect; r.X == 0 && r.Y == 0 {
		t.Fatal("another folder opened where the first was dragged")
	}
	// Large icons make a larger panel.
	medium := d.shell.folderRect
	a.changeDesktopPreferences(func(p *config.DesktopSettings) { p.IconSize = "large" })
	tt.Frame()
	if medium.H != desktopFolderMinHeight {
		t.Fatalf("a folder of few icons is %v tall, want %v", medium.H, desktopFolderMinHeight)
	}
	if r := d.shell.folderRect; r.W <= medium.W || r.H < medium.H {
		t.Fatalf("large icons: %+v, medium %+v", r, medium)
	}
}

func TestDesktopFolderPanelResize(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()
	start := d.shell.folderRect
	drag := func(from ui.Point, dx, dy float32) {
		t.Helper()
		x, y := desktopShellPoint(d, from)
		tt.Press(x, y)
		tt.Move(x+dx/2, y+dy/2)
		tt.Move(x+dx, y+dy)
		tt.Release(x+dx, y+dy)
	}
	// The bottom right corner grows it.
	// (6 DIPs in: the rounded corner clips its tip, as a window's)
	drag(ui.Point{X: start.X + start.W - 6, Y: start.Y + start.H - 6}, 80, -60)
	r := d.shell.folderRect
	if r.X != start.X || r.Y != start.Y || r.W != start.W+80 || r.H != start.H-60 {
		t.Fatalf("corner: %+v from %+v", r, start)
	}
	// The left edge moves it and narrows it, down to the smallest size.
	drag(ui.Point{X: r.X + 2, Y: r.Y + r.H/2}, 2000, 0)
	if n := d.shell.folderRect; n.W != desktopFolderMinW || n.X != r.X+r.W-desktopFolderMinW {
		t.Fatalf("left edge: %+v from %+v", n, r)
	}
	// The top edge not past the desktop's.
	r = d.shell.folderRect
	drag(ui.Point{X: r.X + r.W/2, Y: r.Y + 2}, 0, -3000)
	if n := d.shell.folderRect; n.Y != 0 || n.Y+n.H != r.Y+r.H {
		t.Fatalf("top edge: %+v from %+v", n, r)
	}
	// Reopened, it keeps its size; its icons still in it.
	r = d.shell.folderRect
	d.shell.folder = ""
	tt.Frame()
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()
	if d.shell.folderRect != r {
		t.Fatalf("reopened at %+v, left at %+v", d.shell.folderRect, r)
	}
	if !tt.HasText(desktopAppByID("srv-transfers").name()) {
		t.Fatal("the resized folder lost its icons")
	}
	// Another folder has its own size.
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-system")
	tt.Frame()
	if d.shell.folderRect.W == r.W {
		t.Fatal("another folder took the resized one's size")
	}
}

// renameField is the field renaming a folder, failing when there is none.
func renameField(t *testing.T, tt *ui.Tester) ui.AccessInfo {
	t.Helper()
	field, ok := tt.AccessByRole(ui.RoleTextField, locales.Rename())
	if !ok {
		t.Fatal("no field to rename the folder")
	}
	return field
}

func TestDesktopFolderRename(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	name := func(id string) string {
		f, _ := desktopIconFolder(a.desktopHost(s), id)
		return f.Name
	}
	type_ := func(text string) {
		t.Helper()
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(text)
		tt.Frame()
	}
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()

	// The pencil edits the name, in the panel's header only (not also
	// under the folder's icon on the desktop), and turns into a check.
	desktopShellClick(t, tt, locales.Rename())
	tt.Frame()
	if field := renameField(t, tt); !desktopContains(d.shell.folderRect, ui.Point{X: field.Bounds.X - d.shell.root.X, Y: field.Bounds.Y - d.shell.root.Y}) {
		t.Fatalf("the field is outside the panel: %+v, panel %+v", field.Bounds, d.shell.folderRect)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.Save()); !ok {
		t.Fatal("the pencil did not turn into a check")
	}
	type_("Deploy")
	desktopShellClick(t, tt, locales.Save())
	if got := name("preset-transfer"); got != "Deploy" || d.shell.rename != "" {
		t.Fatalf("the check kept %q, still renaming %q", got, d.shell.rename)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.Rename()); !ok {
		t.Fatal("the check did not turn back into a pencil")
	}

	// Escape keeps the old name.
	desktopShellClick(t, tt, locales.Rename())
	tt.Frame()
	type_("Nope")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := name("preset-transfer"); got != "Deploy" {
		t.Fatalf("Escape kept %q", got)
	}

	// Going on to something else keeps what was typed: closing the panel,
	desktopShellClick(t, tt, locales.Rename())
	tt.Frame()
	type_("Ship")
	// The panel's own ×, the last of its header (the session's tab has a
	// Close too).
	r := d.shell.folderRect
	x, y := desktopShellPoint(d, ui.Point{X: r.X + r.W - 14 - 14, Y: r.Y + desktopFolderHeader/2})
	tt.ClickAt(x, y)
	tt.Frame()
	if got := name("preset-transfer"); got != "Ship" || d.shell.folder != "" {
		t.Fatalf("closing kept %q", got)
	}
	// pressing the desktop elsewhere,
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()
	desktopShellClick(t, tt, locales.Rename())
	tt.Frame()
	type_("Release")
	x, y = desktopShellPoint(d, ui.Point{X: d.area.W - 40, Y: d.area.H - desktopDockHeight - 30})
	tt.ClickAt(x, y)
	tt.Frame()
	if got := name("preset-transfer"); got != "Release" || d.shell.rename != "" {
		t.Fatalf("pressing elsewhere kept %q, still renaming %q", got, d.shell.rename)
	}
	// and opening another folder.
	a.desktopStartRename(d, s, "preset-apps")
	tt.Frame()
	tt.Frame()
	type_("Stack")
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-system")
	if got := name("preset-apps"); got != "Stack" {
		t.Fatalf("opening another folder kept %q", got)
	}
	// An empty name keeps the old one.
	a.desktopStartRename(d, s, "preset-system")
	tt.Frame()
	tt.Frame()
	type_("   ")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := name("preset-system"); got != locales.DesktopFolderSystem() {
		t.Fatalf("an empty name gave %q", got)
	}
}

// A folder's panel is dense white frost with dark text in the light theme,
// and a dark acrylic with light text in the dark one.
func TestDesktopFolderLookFollowsTheme(t *testing.T) {
	saved := theme
	defer func() { theme = saved }()
	theme = lightTheme
	light := desktopFolderLookNow()
	theme = darkTheme
	dark := desktopFolderLookNow()
	if light.tint.A < 180 || light.title.R > 80 {
		t.Fatalf("light: frost %v, title %v", light.tint, light.title)
	}
	if dark.title.R < 200 || dark.tint.R > 60 {
		t.Fatalf("dark: frost %v, title %v", dark.tint, dark.title)
	}
}

// An app opened from a folder comes over the folder, which stays open
// under it, as a folder's window does; pressing either brings it up, and
// only the desktop's background closes the folder.
func TestDesktopFolderStaysOpenUnderItsApps(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	d := a.desktopOf(s)
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	tt.Frame()
	r := d.shell.folderRect
	// Double click the folder's first app.
	x, y := desktopShellPoint(d, ui.Point{X: r.X + desktopFolderPad + 40, Y: r.Y + desktopFolderHeader + desktopFolderPad + 30})
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	if len(d.windows) != 1 {
		t.Fatalf("%d windows opened", len(d.windows))
	}
	w := d.windows[0]
	if d.shell.folder != "preset-transfer" || !d.shell.folderBehind {
		t.Fatalf("the folder: %q, behind %v", d.shell.folder, d.shell.folderBehind)
	}
	// The window is over the folder where they overlap.
	desktopSetWindowRect(w, ui.Rect{X: r.X + 80, Y: r.Y + 60, W: 420, H: 300})
	tt.Frame()
	inBoth := ui.Point{X: r.X + 120, Y: r.Y + 120}
	x, y = desktopShellPoint(d, inBoth)
	tt.ClickAt(x, y)
	if !d.shell.folderBehind || d.shell.folder == "" || d.focused != w {
		t.Fatal("a press where the window covers the folder did not go to the window")
	}
	// Pressing the folder where the window does not cover it brings it up,
	x, y = desktopShellPoint(d, ui.Point{X: r.X + 20, Y: r.Y + r.H - 20})
	tt.ClickAt(x, y)
	if d.shell.folderBehind || d.shell.folder == "" {
		t.Fatal("pressing the folder did not bring it over the window")
	}
	// and the window, where the folder does not cover it, sends it under.
	x, y = desktopShellPoint(d, ui.Point{X: w.x + w.w - 20, Y: w.y + w.h - 20})
	if desktopContains(d.shell.folderRect, ui.Point{X: w.x + w.w - 20, Y: w.y + w.h - 20}) {
		t.Skip("the test window is wholly under the folder at this size")
	}
	tt.ClickAt(x, y)
	if !d.shell.folderBehind || d.shell.folder == "" {
		t.Fatal("pressing the window closed the folder, or left it over the window")
	}
	// The desktop's background closes it.
	x, y = desktopShellPoint(d, ui.Point{X: d.area.W - 30, Y: d.area.H - desktopDockHeight - 30})
	tt.ClickAt(x, y)
	if d.shell.folder != "" {
		t.Fatal("pressing the desktop left the folder open")
	}
	// An app opened from the desktop, not the folder, closes the folder.
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-transfer")
	a.desktopOpenIcon(d, s, string(appTerminal))
	if d.shell.folder != "" {
		t.Fatal("an app opened from the desktop left the folder open")
	}
}

// An app the host lacks, left in a folder by a layout shared with a host
// that has it, takes no place in the folder: no blank tile before the
// apps shown, so the folder's first slot opens its first app.
func TestDesktopFolderHidesAppsTheHostLacks(t *testing.T) {
	a, _, tt, s := desktopShellTestApp(t)
	desktopAppByID(appOpenWrt).available = func(*Session) bool { return false }
	a.changeDesktopIcons(s, func(h *config.DesktopHost) {
		h.Icons = slices.DeleteFunc(h.Icons, func(i config.DesktopIcon) bool { return i.App == string(appOpenWrt) })
		h.Icons = append([]config.DesktopIcon{{App: string(appOpenWrt), Col: -1, Row: -1, Folder: "preset-apps"}}, h.Icons...)
	})
	d := a.desktopOf(s)
	a.desktopOpenIcon(d, s, desktopFolderPrefix+"preset-apps")
	tt.Frame()
	r := d.shell.folderRect
	x, y := desktopShellPoint(d, ui.Point{X: r.X + desktopFolderPad + 40, Y: r.Y + desktopFolderHeader + desktopFolderPad + 30})
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	if len(d.windows) != 1 || d.windows[0].app.id == appOpenWrt {
		t.Fatalf("the folder's first slot opened %d windows", len(d.windows))
	}
}
