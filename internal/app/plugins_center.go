package app

import (
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/pluginhost"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// pluginCenterDialog asks before installing (with the permissions) or
// uninstalling a plugin.
type pluginCenterDialog struct {
	install bool
	id      string
	name    string
	version pluginhost.IndexVersion
	purge   bool
}

func (a *App) pluginCenterOpened(*desktopWindow, any) {
	if a.plugins.index == nil && !a.plugins.fetching {
		a.refreshPluginIndex()
	}
	a.pluginDevTick()
}

func (a *App) pluginCenterView(c *ui.Context, w *desktopWindow) {
	st := &a.plugins
	if a.frame%60 == 0 {
		a.pluginDevTick()
	}
	ui.Column(c).Fill().MinHeight(0).Background(colors.overviewPage).Children(func() {
		if st.store == nil {
			overviewMessage(c, "package", locales.PluginStoreBroken(errText(st.openErr)), nil)
			return
		}
		opsToolbar(c, func() {
			for i, name := range []string{locales.PluginStore(), locales.PluginInstalledTab(len(st.store.IDs()))} {
				b := ui.Button(c.Key(i), name).Checked(st.page == i)
				if st.page == i {
					b.Background(theme.Accent).TextColor(ui.RGB(255, 255, 255))
				}
				if b.Clicked() {
					st.page = i
				}
			}
			ui.Spacer(c)
			a.pluginViaSelect(c)
			if st.fetching {
				ui.Spinner(c).Size(14, 14).Label(locales.DuReading())
			}
			if widgets.IconButton(c, "refresh-cw", locales.ServerRefresh()).Disabled(st.fetching).Clicked() {
				a.refreshPluginIndex()
			}
		})
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(12, 14).Gap(10).Children(func() {
				if st.page == 0 {
					a.pluginStorePage(c, w)
				} else {
					a.pluginInstalledPage(c, w)
				}
			})
		})
	})
	if st.dialog != nil {
		a.pluginCenterDialogView(c)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// pluginViaSelect is the network the store downloads through.
func (a *App) pluginViaSelect(c *ui.Context) {
	st := a.plugins.store.State()
	modes := []config.MihomoVia{config.MihomoViaDirect, config.MihomoViaSystem}
	labels := []string{locales.MihomoDirect(), locales.MihomoSystemProxy()}
	nodes := []string{"", ""}
	for _, n := range a.mihomo.store.Nodes {
		if n.Gone {
			continue
		}
		label := locales.PluginViaNode(a.mihomoNodeLabel(n))
		for i := 2; slices.Contains(labels, label); i++ {
			label = locales.PluginViaNode(a.mihomoNodeLabel(n)) + " (" + strconv.Itoa(i) + ")"
		}
		modes, labels, nodes = append(modes, config.MihomoViaNode), append(labels, label), append(nodes, n.ID)
	}
	current := labels[0]
	for i := range labels {
		if string(modes[i]) == st.Via && nodes[i] == st.ViaNode {
			current = labels[i]
		}
	}
	if ui.Select(c.Key("via"), &current, labels).Label(locales.MihomoDownloadVia()).Width(170).Tooltip(locales.MihomoDownloadVia()).Changed() {
		i := max(0, slices.Index(labels, current))
		if err := a.plugins.store.SetVia(string(modes[i]), nodes[i]); err == nil {
			a.plugins.index, a.plugins.indexErr = nil, nil
			a.refreshPluginIndex()
		}
	}
}

func pluginTile(c *ui.Context, icon, tint string) {
	if !icons.Has(icon) {
		icon = "package"
	}
	color := ui.Hex("#475569")
	if strings.HasPrefix(tint, "#") && len(tint) == 7 {
		color = ui.Hex(tint)
	}
	ui.Column(c).Size(40, 40).Radius(9).Background(color).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, icons.Get(icon)).FontSize(22).TextColor(ui.RGB(255, 255, 255))
	})
}

// pluginCard is a plugin's row in the store or the installed list.
func pluginCard(c *ui.Context, key string, children func()) {
	ui.Row(c.Key(key)).FillWidth().Padding(10, 12).Gap(12).AlignItems(ui.Center).Radius(8).
		Background(theme.Background).BorderWidth(1, 1, 1, 1).BorderColor(colors.line).Children(children)
}

func (a *App) pluginStorePage(c *ui.Context, w *desktopWindow) {
	st := &a.plugins
	lang := i18n.Locale()
	widgets.Muted(c, locales.PluginStoreNote()).FillWidth()
	switch {
	case st.indexErr != nil:
		message := locales.PluginIndexFailed(errText(st.indexErr))
		if st.indexErr == errPluginNotPublished {
			message = locales.PluginIndexMissing()
		}
		ui.Text(c, message).TextColor(theme.Danger).Selectable()
		return
	case st.index == nil:
		if !st.fetching {
			widgets.Muted(c, locales.PluginIndexNone())
		}
		return
	case len(st.index.Plugins) == 0:
		widgets.Muted(c, locales.PluginIndexEmpty())
		return
	}
	appVersion := a.plat.Updates().Version
	for _, p := range pluginSorted(st.index) {
		latest := p.Latest()
		if latest == nil {
			continue
		}
		installed := a.pluginInstalledVersion(p.ID)
		pluginCard(c, "store-"+p.ID, func() {
			pluginTile(c, p.Icon, p.Tint)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.Name.In(lang)).Bold().SingleLine()
					widgets.Muted(c, "v"+latest.Version).FontSize(12)
				})
				widgets.Muted(c, p.Description.In(lang)).FontSize(12)
				widgets.Muted(c, strings.Join(pluginPermissions(latest.Permissions), " · ")).FontSize(11)
				a.pluginStatusLine(c, p.ID)
			})
			ui.Row(c).Gap(6).Shrink(0).Children(func() {
				busy := st.busy[p.ID] != ""
				switch {
				case !pluginhost.AppAllows(latest.App, appVersion):
					widgets.Muted(c, locales.PluginNeedsApp(latest.App)).FontSize(12)
				case installed == "":
					if ui.PrimaryButton(c.Key("install"), locales.PluginInstall()).Disabled(busy).Clicked() {
						st.dialog = &pluginCenterDialog{install: true, id: p.ID, name: p.Name.In(lang), version: *latest}
					}
				case pluginhost.CompareVersions(latest.Version, installed) > 0 && !a.pluginIsDev(p.ID):
					if ui.PrimaryButton(c.Key("update"), locales.PluginUpdate(latest.Version)).Disabled(busy).Clicked() {
						st.dialog = &pluginCenterDialog{install: true, id: p.ID, name: p.Name.In(lang), version: *latest}
					}
				default:
					a.pluginOpenButton(c, w, p.ID)
				}
			})
		})
	}
}

func (a *App) pluginIsDev(id string) bool {
	in := a.plugins.store.State().Plugins[id]
	return in != nil && in.Dev != ""
}

// pluginStatusLine is what is being done to a plugin, or what was.
func (a *App) pluginStatusLine(c *ui.Context, id string) {
	st := &a.plugins
	switch {
	case st.busy[id] != "":
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(12, 12).Label(st.busy[id])
			widgets.Muted(c, st.busy[id]).FontSize(12)
		})
	case st.errs[id] != nil:
		ui.Text(c, pluginErrText(st.errs[id])).TextColor(theme.Danger).FontSize(12).Selectable()
	case st.broken[id] != nil:
		ui.Text(c, locales.PluginLoadFailed(pluginErrText(st.broken[id]))).TextColor(theme.Danger).FontSize(12).Selectable()
	case st.note[id] != "":
		ui.Text(c, st.note[id]).TextColor(theme.Success).FontSize(12)
	}
}

// pluginOpenButton opens an installed plugin on the window's desktop.
func (a *App) pluginOpenButton(c *ui.Context, w *desktopWindow, id string) {
	app := desktopAppByID(pluginAppID(id))
	usable := app != nil && w.session != nil && (app.available == nil || app.available(w.session))
	if ui.Button(c.Key("open"), locales.PluginOpen()).Disabled(!usable).Clicked() && usable {
		a.desktopOpen(w.session, app.id, nil)
	}
}

func (a *App) pluginInstalledPage(c *ui.Context, w *desktopWindow) {
	st := &a.plugins
	lang := i18n.Locale()
	state := st.store.State()
	ids := st.store.IDs()
	if len(ids) == 0 {
		widgets.Muted(c, locales.PluginNoneInstalled())
	}
	for _, id := range ids {
		in := state.Plugins[id]
		p := st.loaded[id]
		name, description, icon, tint := id, "", "package", ""
		if p != nil {
			name, description, icon, tint = p.Name.In(lang), p.Description.In(lang), p.Icon, p.Tint
		}
		pluginCard(c, "installed-"+id, func() {
			pluginTile(c, icon, tint)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, name).Bold().SingleLine()
					widgets.Muted(c, "v"+in.Version).FontSize(12)
					if in.Dev != "" {
						ui.Text(c, locales.PluginDevBadge()).FontSize(11).TextColor(colors.problemText)
					}
				})
				if description != "" {
					widgets.Muted(c, description).FontSize(12)
				}
				if in.Dev != "" {
					widgets.Muted(c, in.Dev).FontSize(11).SingleLine()
				}
				a.pluginStatusLine(c, id)
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
				on := !in.Disabled
				if ui.Checkbox(c.Key("on"), &on, locales.PluginEnabled()).Disabled(st.busy[id] != "").Changed() {
					a.setPluginOff(id, !on)
				}
				if on {
					a.pluginOpenButton(c, w, id)
				}
				if ui.Button(c.Key("remove"), locales.PluginUninstall()).Disabled(st.busy[id] != "").Clicked() {
					st.dialog = &pluginCenterDialog{id: id, name: name}
				}
			})
		})
	}
	ui.Column(c).FillWidth().Gap(6).PaddingY(8).Children(func() {
		ui.Text(c, locales.PluginDevTitle()).Bold()
		widgets.Muted(c, locales.PluginDevNote()).FillWidth().FontSize(12)
		if ui.Button(c, locales.PluginDevAdd()).AlignSelf(ui.Start).Clicked() {
			a.addDevPlugin()
		}
		if st.devErr != nil {
			ui.Text(c, pluginErrText(st.devErr)).TextColor(theme.Danger).Selectable().FontSize(12)
		}
	})
}

func (a *App) pluginCenterDialogView(c *ui.Context) {
	st := &a.plugins
	d := st.dialog
	open := true
	ui.Modal(c.Key("plugin-center-dialog"), &open, func() {
		width, _ := c.Size()
		ui.Column(c).Width(min(max(width-48, 240), 480)).Gap(10).Children(func() {
			if d.install {
				ui.Text(c, locales.PluginInstallTitle(d.name, d.version.Version)).FontSize(16).Bold()
				widgets.Muted(c, locales.PluginInstallPerms())
				for _, perm := range pluginPermissions(d.version.Permissions) {
					ui.Text(c, "• "+perm)
				}
				ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
					if ui.Button(c, locales.Cancel()).Clicked() {
						open = false
					}
					if ui.PrimaryButton(c, locales.PluginInstallNow()).Clicked() {
						a.installPlugin(d.id, d.version)
						open = false
					}
				})
				return
			}
			ui.Text(c, locales.PluginUninstallTitle(d.name)).FontSize(16).Bold()
			widgets.Muted(c, locales.PluginUninstallNote()).FillWidth()
			ui.Checkbox(c, &d.purge, locales.PluginUninstallPurge())
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, locales.PluginUninstall()).Background(theme.Danger).Clicked() {
					a.uninstallPlugin(d.id, d.purge)
					open = false
				}
			})
		})
	})
	if !open {
		st.dialog = nil
	}
}
