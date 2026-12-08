package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/pluginhost"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// A plugin's window, drawn from its ui.json as BaoTa draws its plugins: a
// menu on the left, a toolbar, a banner the table's action may return,
// the table with its links, and forms, confirmations and logs in dialogs.
// Every action runs on the plugin's instance off the UI thread.

// pluginWindow is a plugin window's state.
type pluginWindow struct {
	p        *pluginhost.Plugin
	host     *pluginHost
	inst     *pluginhost.Instance
	startErr error
	life     context.Context
	stop     context.CancelFunc

	menu    string
	rows    []map[string]any
	banner  map[string]any
	loaded  bool
	loading bool
	err     string
	gen     int
	table   ui.ListState
	row     int

	dialog *pluginDialog
	// busy is the label of an action without a log that runs; toast what
	// the last one said.
	busy     string
	toast    string
	toastErr bool
}

// The kinds of a plugin window's dialog.
const (
	pluginDialogForm = iota
	pluginDialogSettings
	pluginDialogConfirm
	pluginDialogLog
)

// pluginDialog is the dialog of a plugin window: a form (the settings'
// too), a confirmation, or the log of an action.
type pluginDialog struct {
	kind  int
	title string
	text  string

	form    *pluginhost.Form
	fields  []pluginhost.Field
	values  map[string]string
	bools   map[string]bool
	options map[string][]pluginhost.Option
	saved   map[string]bool
	// stored says the settings dialog found settings to clear; clearAsk
	// that the user asked to clear them, to confirm.
	stored, clearAsk bool
	row              map[string]any
	help             []pluginhost.Link
	loading          int
	busy             bool
	err              string

	button pluginhost.Button

	log     string
	running bool
	result  string
	failed  bool
}

func (a *App) pluginWindowOpened(w *desktopWindow, _ any) {
	if w.state != nil {
		return
	}
	id := strings.TrimPrefix(string(w.app.id), pluginAppPrefix)
	pw := &pluginWindow{p: a.plugins.loaded[id], row: -1}
	pw.life, pw.stop = context.WithCancel(context.Background())
	w.state = pw
	if pw.p == nil {
		pw.startErr = errors.New(locales.PluginNotInstalled())
		return
	}
	s := w.session
	pw.host = &pluginHost{a: a}
	if s != nil && s.Host != nil {
		pw.host.title, pw.host.id = s.Host.Title(), s.Host.ID
	}
	if pw.p.Scope == pluginhost.ScopeGlobal {
		pw.host.id = ""
	}
	pw.host.update(s)
	pw.inst, pw.startErr = pluginhost.Start(pw.p, pw.host, a.plugins.store.Data(pw.p.ID))
	if len(pw.p.UI.Menu) > 0 {
		pw.menu = pw.p.UI.Menu[0].ID
	}
	if pw.startErr == nil {
		a.pluginRefresh(w, pw)
	}
}

func (a *App) pluginWindowClosed(w *desktopWindow) {
	if pw, ok := w.state.(*pluginWindow); ok {
		pw.stop()
		if pw.inst != nil {
			pw.inst.Close()
		}
	}
}

// pluginCall runs action with args on the window's instance, off the UI
// thread, then calls then on the UI thread unless the window closed.
func (a *App) pluginCall(w *desktopWindow, pw *pluginWindow, action string, args map[string]any, timeout time.Duration, output func(string), then func(any, error)) {
	pw.host.update(w.session)
	ctx, cancel := context.WithTimeout(pw.life, timeout)
	inst := pw.inst
	go func() {
		defer cancel()
		v, err := inst.Call(ctx, action, args, output)
		a.post(func() {
			if pw.life.Err() == nil {
				then(v, err)
			}
		})
	}()
}

// pluginErrText is what the user reads of a plugin's error.
func pluginErrText(err error) string {
	var actionErr *pluginhost.ActionError
	switch {
	case errors.As(err, &actionErr):
		return actionErr.Message
	case errors.Is(err, context.DeadlineExceeded):
		return locales.SysInfoTimeout()
	case errors.Is(err, context.Canceled):
		return locales.DuCanceled()
	}
	return opsTail(err.Error())
}

// pluginArgs are the arguments of an action: the row's fields, the menu.
func (pw *pluginWindow) args(row map[string]any) map[string]any {
	args := map[string]any{}
	for k, v := range row {
		args[k] = v
	}
	args["menu"] = pw.menu
	return args
}

func (a *App) pluginRefresh(w *desktopWindow, pw *pluginWindow) {
	t := pw.p.UI.Table
	if t == nil || pw.inst == nil {
		return
	}
	pw.gen++
	gen := pw.gen
	pw.loading = true
	a.pluginCall(w, pw, t.Source, pw.args(nil), 2*time.Minute, nil, func(v any, err error) {
		if gen != pw.gen {
			return
		}
		pw.loading, pw.loaded = false, true
		if err != nil {
			pw.err = pluginErrText(err)
			return
		}
		pw.err = ""
		m, _ := v.(map[string]any)
		pw.rows = pluginRows(m["rows"])
		pw.banner, _ = m["banner"].(map[string]any)
		if pw.row >= len(pw.rows) {
			pw.row = -1
		}
	})
}

func pluginRows(v any) []map[string]any {
	list, _ := v.([]any)
	rows := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// pluginButtonOf reads a button an action returned, as a banner's.
func pluginButtonOf(v any) (pluginhost.Button, bool) {
	var b pluginhost.Button
	m, ok := v.(map[string]any)
	if !ok {
		return b, false
	}
	data, err := json.Marshal(m)
	if err != nil || json.Unmarshal(data, &b) != nil {
		return b, false
	}
	return b, b.Settings || b.Form != "" || b.Action != "" || strings.HasPrefix(b.URL, "https://")
}

// pluginButton does what a button or a link says, for row.
func (a *App) pluginButton(c *ui.Context, w *desktopWindow, pw *pluginWindow, b pluginhost.Button, row map[string]any) {
	lang := i18n.Locale()
	switch {
	case b.URL != "":
		c.OpenURL(b.URL)
	case b.Settings:
		a.pluginOpenSettings(w, pw)
	case b.Form != "":
		a.pluginOpenForm(w, pw, b.Form, row)
	case b.Action != "":
		if confirm := b.Confirm.In(lang); confirm != "" {
			pw.dialog = &pluginDialog{kind: pluginDialogConfirm, title: b.Label.In(lang), text: pluginhost.Fill(confirm, row), button: b, row: row}
			return
		}
		a.pluginRunAction(w, pw, b, row)
	}
}

// pluginRunAction runs a button's action: in a log dialog when it says,
// else behind the toolbar's spinner.
func (a *App) pluginRunAction(w *desktopWindow, pw *pluginWindow, b pluginhost.Button, row map[string]any) {
	label := b.Label.In(i18n.Locale())
	if pw.busy != "" {
		return
	}
	if b.Log {
		d := &pluginDialog{kind: pluginDialogLog, title: label, running: true}
		pw.dialog = d
		a.pluginRunLogged(w, pw, d, b.Action, pw.args(row))
		return
	}
	pw.busy, pw.toast = label, ""
	a.pluginCall(w, pw, b.Action, pw.args(row), 5*time.Minute, nil, func(v any, err error) {
		pw.busy = ""
		pw.toast, pw.toastErr = pluginResultText(v, err)
		a.pluginRefresh(w, pw)
	})
}

// pluginResultText is what an action's result says: its msg, or its
// error.
func pluginResultText(v any, err error) (string, bool) {
	if err != nil {
		return pluginErrText(err), true
	}
	if m, ok := v.(map[string]any); ok {
		if msg := pluginhost.Str(m["msg"]); msg != "" {
			return msg, false
		}
	}
	return locales.DuFinished(), false
}

// pluginRunLogged runs action in the log dialog d, showing its output as
// it comes.
func (a *App) pluginRunLogged(w *desktopWindow, pw *pluginWindow, d *pluginDialog, action string, args map[string]any) {
	d.kind, d.running, d.log, d.result, d.failed = pluginDialogLog, true, "", "", false
	output := func(chunk string) {
		a.post(func() { d.log = opsTail(d.log + chunk) })
	}
	a.pluginCall(w, pw, action, args, 15*time.Minute, output, func(v any, err error) {
		d.running = false
		d.result, d.failed = pluginResultText(v, err)
		a.pluginRefresh(w, pw)
	})
}

func (a *App) pluginOpenForm(w *desktopWindow, pw *pluginWindow, name string, row map[string]any) {
	f := pw.p.UI.Forms[name]
	if f == nil {
		return
	}
	lang := i18n.Locale()
	d := &pluginDialog{
		kind: pluginDialogForm, form: f, fields: f.Fields, row: row, help: f.Help,
		title: pluginhost.Fill(f.Title.In(lang), row), text: pluginhost.Fill(f.Description.In(lang), row),
		values: map[string]string{}, bools: map[string]bool{}, options: map[string][]pluginhost.Option{},
	}
	for _, field := range f.Fields {
		d.values[field.Name] = field.Default
		d.bools[field.Name] = field.Default == "true"
	}
	pw.dialog = d
	if f.Load != "" {
		d.loading++
		a.pluginCall(w, pw, f.Load, pw.args(row), time.Minute, nil, func(v any, err error) {
			d.loading--
			if err != nil {
				d.err = pluginErrText(err)
				return
			}
			m, _ := v.(map[string]any)
			values, _ := m["values"].(map[string]any)
			for k, val := range values {
				if b, ok := val.(bool); ok {
					d.bools[k] = b
				} else {
					d.values[k] = pluginhost.Str(val)
				}
			}
		})
	}
	for _, field := range f.Fields {
		if field.OptionsAction == "" {
			continue
		}
		d.loading++
		a.pluginCall(w, pw, field.OptionsAction, pw.args(row), time.Minute, nil, func(v any, err error) {
			d.loading--
			if err != nil {
				d.err = pluginErrText(err)
				return
			}
			list, _ := v.([]any)
			var opts []pluginhost.Option
			for _, item := range list {
				m, _ := item.(map[string]any)
				opts = append(opts, pluginhost.Option{Value: pluginhost.Str(m["value"]), Label: pluginhost.Text{"": pluginhost.Str(m["label"])}})
			}
			d.options[field.Name] = opts
			if d.values[field.Name] == "" && len(opts) > 0 {
				d.values[field.Name] = opts[0].Value
			}
		})
	}
}

func (a *App) pluginOpenSettings(w *desktopWindow, pw *pluginWindow) {
	p := pw.p
	lang := i18n.Locale()
	d := &pluginDialog{
		kind: pluginDialogSettings, title: locales.PluginSettings(p.Name.In(lang)),
		values: map[string]string{}, bools: map[string]bool{}, options: map[string][]pluginhost.Option{}, saved: map[string]bool{},
	}
	if f := p.UI.SettingsForm; f != nil {
		if title := f.Title.In(lang); title != "" {
			d.title = title
		}
		d.help = f.Help
	}
	for _, s := range p.Settings {
		d.fields = append(d.fields, pluginhost.Field{
			Name: s.Key, Label: s.Label, Type: s.Type, Placeholder: s.Placeholder, Help: s.Help,
			Required: s.Required && !s.Secret(), Default: s.Default, Options: s.Options,
		})
	}
	pw.dialog = d
	d.loading++
	inst := pw.inst
	go func() {
		st, err := inst.Settings()
		a.post(func() {
			d.loading--
			if err != nil {
				d.err = pluginErrText(err)
				return
			}
			for k, v := range st.Values {
				d.values[k] = v
				d.bools[k] = v == "true"
				d.stored = d.stored || v != ""
			}
			d.saved = st.Saved
			for _, saved := range st.Saved {
				d.stored = d.stored || saved
			}
		})
	}()
}

// pluginClearSettings deletes the settings of the window's host, after the
// user agreed in the settings dialog d.
func (a *App) pluginClearSettings(w *desktopWindow, pw *pluginWindow, d *pluginDialog) {
	if d.busy {
		return
	}
	d.busy, d.err = true, ""
	inst := pw.inst
	pw.host.update(w.session)
	go func() {
		err := inst.ClearSettings()
		a.post(func() {
			if pw.life.Err() != nil {
				return
			}
			d.busy = false
			if err != nil {
				d.err = pluginErrText(err)
				return
			}
			if pw.dialog == d {
				pw.dialog = nil
			}
			pw.toast, pw.toastErr = locales.PluginSettingsCleared(), false
			a.pluginRefresh(w, pw)
		})
	}()
}

// pluginCheckFields checks d's fields before it submits: what is required
// and the patterns. It returns what is wrong, "" for nothing.
func pluginCheckFields(d *pluginDialog) string {
	lang := i18n.Locale()
	for _, f := range d.fields {
		if f.Type == pluginhost.FieldCheckbox {
			continue
		}
		v := strings.TrimSpace(d.values[f.Name])
		label := f.Label.In(lang)
		if v == "" {
			if f.Required && !(f.Type == pluginhost.FieldPassword && d.saved[f.Name]) {
				return locales.PluginFieldRequired(label)
			}
			continue
		}
		if f.Pattern != "" {
			if re, err := regexp.Compile(f.Pattern); err == nil && !re.MatchString(v) {
				if msg := f.Message.In(lang); msg != "" {
					return msg
				}
				return locales.PluginFieldInvalid(label)
			}
		}
	}
	return ""
}

func (a *App) pluginSubmit(w *desktopWindow, pw *pluginWindow, d *pluginDialog) {
	if d.busy || d.loading > 0 {
		return
	}
	if d.err = pluginCheckFields(d); d.err != "" {
		return
	}
	if d.kind == pluginDialogSettings {
		values := map[string]string{}
		for _, f := range d.fields {
			values[f.Name] = strings.TrimSpace(d.values[f.Name])
			if f.Type == pluginhost.FieldCheckbox {
				values[f.Name] = map[bool]string{true: "true", false: "false"}[d.bools[f.Name]]
			}
		}
		d.busy = true
		inst := pw.inst
		pw.host.update(w.session)
		go func() {
			ctx, cancel := context.WithTimeout(pw.life, 2*time.Minute)
			defer cancel()
			err := inst.SaveSettings(ctx, values)
			a.post(func() {
				if pw.life.Err() != nil {
					return
				}
				d.busy = false
				if err != nil {
					d.err = pluginErrText(err)
					return
				}
				if pw.dialog == d {
					pw.dialog = nil
				}
				pw.toast, pw.toastErr = locales.PluginSettingsSaved(), false
				a.pluginRefresh(w, pw)
			})
		}()
		return
	}
	args := pw.args(d.row)
	for _, f := range d.fields {
		if f.Type == pluginhost.FieldCheckbox {
			args[f.Name] = d.bools[f.Name]
		} else {
			args[f.Name] = strings.TrimSpace(d.values[f.Name])
		}
	}
	if d.form.Log {
		a.pluginRunLogged(w, pw, d, d.form.Submit, args)
		return
	}
	d.busy = true
	a.pluginCall(w, pw, d.form.Submit, args, 5*time.Minute, nil, func(v any, err error) {
		d.busy = false
		if err != nil {
			d.err = pluginErrText(err)
			return
		}
		if pw.dialog == d {
			pw.dialog = nil
		}
		pw.toast, pw.toastErr = pluginResultText(v, nil)
		a.pluginRefresh(w, pw)
	})
}

// pluginWindowView draws a plugin's window.
func (a *App) pluginWindowView(c *ui.Context, w *desktopWindow) {
	pw, _ := w.state.(*pluginWindow)
	s := w.session
	ui.Column(c).Fill().MinHeight(0).Background(colors.overviewPage).Children(func() {
		switch {
		case pw == nil:
		case pw.startErr != nil:
			overviewMessage(c, "package", locales.PluginLoadFailed(pluginErrText(pw.startErr)), nil)
		case pw.p.Scope == pluginhost.ScopeServer && (s == nil || s.status != statusConnected):
			overviewMessage(c, "unplug", s.statusText(), func() {
				if ui.Button(c, locales.Reconnect()).Disabled(s.status == statusConnecting).Clicked() {
					a.reconnect(s)
				}
			})
		default:
			if !pw.loaded && !pw.loading {
				a.pluginRefresh(w, pw)
			}
			a.pluginLayout(c, w, pw)
		}
	})
	if pw != nil && pw.dialog != nil {
		a.pluginDialogView(c, w, pw)
	}
}

func (a *App) pluginLayout(c *ui.Context, w *desktopWindow, pw *pluginWindow) {
	lang := i18n.Locale()
	ui.Row(c).Fill().MinHeight(0).Children(func() {
		if menu := pw.p.UI.Menu; len(menu) > 0 {
			ui.Column(c).Width(136).FillHeight().Padding(6, 0).BorderWidth(0, 1, 0, 0).BorderColor(colors.line).Children(func() {
				for _, item := range menu {
					chosen := item.ID == pw.menu
					b := ui.ButtonBase(c.Key("menu-"+item.ID)).FillWidth().Padding(9, 14).Label(item.Label.In(lang))
					if chosen {
						b.Background(theme.Accent.Alpha(0.12))
					} else if b.Hovered() {
						b.Background(theme.Text.Alpha(0.06))
					}
					b.Children(func() {
						t := ui.Text(c, item.Label.In(lang)).SingleLine()
						if chosen {
							t.TextColor(theme.Accent).Bold()
						}
					})
					if b.Clicked() && !chosen {
						pw.menu, pw.rows, pw.banner, pw.loaded = item.ID, nil, nil, false
						a.pluginRefresh(w, pw)
					}
				}
			})
		}
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			opsToolbar(c, func() {
				for i, b := range pw.p.UI.Toolbar {
					label := b.Label.In(lang)
					key := c.Key("tool-" + strconv.Itoa(i))
					var button ui.Element
					if b.Primary {
						button = ui.PrimaryButton(key, label)
					} else {
						button = ui.Button(key, label)
					}
					if button.Disabled(pw.busy != "").Clicked() {
						a.pluginButton(c, w, pw, b, nil)
					}
				}
				ui.Spacer(c)
				if pw.loading || pw.busy != "" {
					ui.Spinner(c).Size(14, 14).Label(locales.DuReading())
				}
				if pw.busy != "" {
					widgets.Muted(c, pw.busy).SingleLine()
				}
				if widgets.IconButton(c, "refresh-cw", locales.ServerRefresh()).Disabled(pw.loading).Clicked() {
					a.pluginRefresh(w, pw)
				}
			})
			a.pluginBanner(c, w, pw)
			if pw.err != "" {
				ui.Text(c, pw.err).TextColor(theme.Danger).Selectable().Padding(6, 12)
			}
			if t := pw.p.UI.Table; t != nil {
				a.pluginTable(c, w, pw, t)
			}
			ui.Row(c).FillWidth().Padding(5, 12).Gap(10).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(colors.line).Children(func() {
				widgets.Muted(c, locales.PluginRows(len(pw.rows))).SingleLine()
				if pw.toast != "" {
					color := theme.Success
					if pw.toastErr {
						color = theme.Danger
					}
					ui.Text(c, pw.toast).TextColor(color).SingleLine().Shrink(1).MinWidth(0).Tooltip(pw.toast)
				}
			})
		})
	})
}

func (a *App) pluginBanner(c *ui.Context, w *desktopWindow, pw *pluginWindow) {
	b := pw.banner
	text := pluginhost.Str(b["text"])
	if text == "" {
		return
	}
	color := theme.Text
	switch pluginhost.Str(b["kind"]) {
	case "warning":
		color = colors.problemText
	case "danger":
		color = theme.Danger
	}
	ui.Row(c).FillWidth().Padding(8, 12).Gap(10).AlignItems(ui.Center).Background(colors.note).Children(func() {
		ui.Text(c, text).TextColor(color).Grow(1).MinWidth(0).Selectable()
		if button, ok := pluginButtonOf(b["button"]); ok {
			if ui.Button(c.Key("banner"), button.Label.In(i18n.Locale())).Disabled(pw.busy != "").Clicked() {
				a.pluginButton(c, w, pw, button, nil)
			}
		}
	})
}

// pluginLink is a link in a table's cell; selected says its row is, whose
// background is the accent.
func pluginLink(c *ui.Context, label string, danger, selected bool) bool {
	color := theme.Accent
	if danger {
		color = theme.Danger
	}
	if selected {
		color = ui.RGB(255, 255, 255)
	}
	b := ui.ButtonBase(c).Label(label).Radius(3).PaddingX(2)
	if b.Hovered() {
		b.Background(color.Alpha(0.15))
	}
	b.Children(func() {
		t := ui.Text(c, label).TextColor(color).SingleLine()
		if selected {
			t.Underline()
		}
	})
	return b.Clicked()
}

func pluginVisible(b pluginhost.Button, row map[string]any) bool {
	return (b.When == "" || pluginhost.Truthy(row[b.When])) && (b.Unless == "" || !pluginhost.Truthy(row[b.Unless]))
}

func (a *App) pluginTable(c *ui.Context, w *desktopWindow, pw *pluginWindow, t *pluginhost.Table) {
	lang := i18n.Locale()
	rows := pw.rows
	if len(rows) == 0 && pw.loaded {
		ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			widgets.Muted(c, t.Empty.In(lang))
		})
		return
	}
	columns := make([]ui.TableColumn, len(t.Columns))
	for i, col := range t.Columns {
		columns[i] = ui.TableColumn{Title: col.Title.In(lang), MinWidth: 90}
		if col.Width > 0 {
			columns[i].Width = col.Width
		}
	}
	state := &pw.table
	state.Selected, state.Selection, state.Sort = &pw.row, nil, nil
	state.Key = func(i int) any {
		if t.Key != "" {
			return pluginhost.Str(rows[i][t.Key])
		}
		return i
	}
	state.Label = func(i int) string { return pluginhost.Str(rows[i][t.Columns[0].Field]) }
	state.CellMenu = func(menu *ui.Menu, i, col int) {
		if text := pluginhost.Str(rows[i][t.Columns[col].Field]); text != "" && menu.Item(locales.Copy()).Chosen() {
			c.WriteClipboard(text)
		}
	}
	ui.Table(c.Key("plugin-rows"), state, columns, len(rows), func(i, ci int) {
		row, col := rows[i], t.Columns[ci]
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			text := pluginhost.Str(row[col.Field])
			if text != "" {
				label := ui.Text(c, text).SingleLine().Shrink(1).MinWidth(0).Tooltip(text)
				switch pluginhost.Str(row[col.Color]) {
				case "danger":
					label.TextColor(theme.Danger)
				case "success":
					label.TextColor(theme.Success)
				case "warning":
					label.TextColor(colors.problemText)
				case "muted":
					label.TextColor(theme.TextMuted)
				}
			}
			first := text == ""
			for li, b := range col.Links {
				if !pluginVisible(b, row) {
					continue
				}
				if !first {
					ui.Text(c, "|").TextColor(theme.TextMuted)
				}
				first = false
				if pluginLink(c.Key(li), b.Label.In(lang), b.Danger, pw.row == i) && pw.busy == "" {
					a.pluginButton(c, w, pw, b, row)
				}
			}
		})
	}).Grow(1).MinHeight(0).Label(pw.p.Name.In(lang))
}

func (a *App) pluginDialogView(c *ui.Context, w *desktopWindow, pw *pluginWindow) {
	d := pw.dialog
	open := true
	lang := i18n.Locale()
	ui.Modal(c.Key("plugin-dialog"), &open, func() {
		width, height := c.Size()
		ui.Column(c).Width(min(max(width-48, 240), 520)).Gap(10).Children(func() {
			ui.Text(c, d.title).FontSize(16).Bold()
			switch d.kind {
			case pluginDialogConfirm:
				ui.Text(c, d.text).Selectable()
				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
					if ui.Button(c, locales.Cancel()).Clicked() {
						open = false
					}
					button := ui.PrimaryButton(c, d.button.Label.In(lang))
					if d.button.Danger {
						button.Background(theme.Danger)
					}
					if button.Clicked() {
						pw.dialog = nil
						a.pluginRunAction(w, pw, d.button, d.row)
					}
				})
			case pluginDialogLog:
				a.pluginLogView(c, d, height, &open)
			default:
				a.pluginFormView(c, w, pw, d, &open)
			}
		})
	})
	if !open && !d.running && !d.busy && pw.dialog == d {
		pw.dialog = nil
	}
}

func (a *App) pluginLogView(c *ui.Context, d *pluginDialog, height float32, open *bool) {
	switch {
	case d.running:
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Spinner(c).Size(16, 16).Label(locales.DuWorking())
			ui.Text(c, locales.DuWorking())
		})
	case d.failed:
		ui.Text(c, d.result).TextColor(theme.Danger).Selectable()
	default:
		ui.Text(c, d.result).TextColor(theme.Success).Selectable()
	}
	if d.log != "" {
		ui.Scroll(c).FillWidth().MaxHeight(max(height/2, 120)).Padding(7, 9).Radius(5).Background(colors.note).Children(func() {
			ui.Text(c, d.log).Selectable().Font("monospace").FontSize(12)
		})
	}
	if ui.Button(c, locales.Close()).AlignSelf(ui.End).Disabled(d.running).Clicked() {
		*open = false
	}
}

func (a *App) pluginFormView(c *ui.Context, w *desktopWindow, pw *pluginWindow, d *pluginDialog, open *bool) {
	lang := i18n.Locale()
	if d.text != "" {
		widgets.Muted(c, d.text).FillWidth()
	}
	for _, f := range d.fields {
		label := f.Label.In(lang)
		key := c.Key("field-" + f.Name)
		switch f.Type {
		case pluginhost.FieldCheckbox:
			v := d.bools[f.Name]
			ui.Checkbox(key, &v, label).Disabled(d.busy)
			d.bools[f.Name] = v
		case pluginhost.FieldSelect:
			opts := d.options[f.Name]
			if len(opts) == 0 {
				opts = f.Options
			}
			labels := make([]string, len(opts))
			current := ""
			for i, o := range opts {
				labels[i] = o.Label.In(lang)
				if o.Value == d.values[f.Name] {
					current = labels[i]
				}
			}
			ui.Field(key, label, func() {
				if ui.Select(c, &current, labels).Label(label).FillWidth().Disabled(d.busy || len(opts) == 0).Changed() {
					for i := range labels {
						if labels[i] == current {
							d.values[f.Name] = opts[i].Value
						}
					}
				}
			})
		case pluginhost.FieldTextarea:
			v := d.values[f.Name]
			ui.Field(key, label, func() {
				ui.TextArea(c, &v).Label(label).FillWidth().Height(110).Disabled(d.busy)
			})
			d.values[f.Name] = v
		default:
			v := d.values[f.Name]
			ui.Field(key, label, func() {
				in := ui.TextInput(c, &v).Label(label).FillWidth().Disabled(d.busy)
				placeholder := f.Placeholder.In(lang)
				if f.Type == pluginhost.FieldPassword {
					in.Password()
					if d.saved[f.Name] {
						placeholder = locales.PluginSecretKept()
					}
				}
				if placeholder != "" {
					in.Placeholder(placeholder)
				}
				if in.Submitted() {
					a.pluginSubmit(w, pw, d)
				}
			})
			d.values[f.Name] = v
		}
		if help := f.Help.In(lang); help != "" {
			widgets.Muted(c, help).FontSize(12)
		}
	}
	for _, l := range d.help {
		ui.Link(c, l.Label.In(lang), l.URL)
	}
	if d.err != "" {
		ui.Text(c, d.err).TextColor(theme.Danger).Selectable()
	}
	if d.clearAsk {
		ui.Text(c, locales.PluginSettingsClearAsk()).TextColor(theme.Danger).FillWidth()
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
			if d.busy {
				ui.Spinner(c).Size(14, 14).Label(locales.DuWorking())
			}
			if ui.Button(c, locales.Cancel()).Disabled(d.busy).Clicked() {
				d.clearAsk = false
			}
			if ui.PrimaryButton(c, locales.PluginSettingsClear()).Background(theme.Danger).Disabled(d.busy).Clicked() {
				a.pluginClearSettings(w, pw, d)
			}
		})
		return
	}
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
		if d.kind == pluginDialogSettings && d.stored {
			if ui.Button(c, locales.PluginSettingsClear()).TextColor(theme.Danger).Disabled(d.busy || d.loading > 0).Clicked() {
				d.clearAsk = true
			}
			ui.Spacer(c)
		}
		if d.loading > 0 || d.busy {
			ui.Spinner(c).Size(14, 14).Label(locales.DuWorking())
		}
		if ui.Button(c, locales.Close()).Disabled(d.busy).Clicked() {
			*open = false
		}
		submit := locales.Save()
		if d.form != nil {
			if label := d.form.SubmitLabel.In(lang); label != "" {
				submit = label
			}
		}
		if ui.PrimaryButton(c, submit).Disabled(d.busy || d.loading > 0).Clicked() {
			a.pluginSubmit(w, pw, d)
		}
	})
}
