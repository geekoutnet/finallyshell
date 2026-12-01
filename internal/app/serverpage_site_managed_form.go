package app

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

var siteManagedRouteKinds = [...]string{"static", "proxy", "redirect"}

type siteManagedForm struct {
	generation         uint64
	revision, id       string
	names, route, dest string
	kind               int
	enabled            bool
}

func newSiteManagedForm(v monitor.NginxDockerOverview, site *monitor.NginxDockerSite) *siteManagedForm {
	if v.Binding == nil {
		return nil
	}
	f := &siteManagedForm{generation: v.Generation, revision: v.Binding.Revision, enabled: true, route: "/", dest: monitor.NginxDockerStaticRoot}
	if site == nil {
		return f
	}
	model := site.NginxManagedSite
	if len(model.Routes) != 1 || len(model.Listeners) != 0 || model.Certificate != "" || model.Key != "" {
		return nil
	}
	r := model.Routes[0]
	f.kind = slices.Index(siteManagedRouteKinds[:], r.Kind)
	if f.kind < 0 || r.Exact || r.WebSocket || len(r.Headers) != 0 {
		return nil
	}
	f.id, f.enabled = site.ID, site.Enabled
	f.names, f.route, f.dest = strings.Join(model.Names, ", "), r.Path, r.Target
	return f
}

func (f *siteManagedForm) apply(v monitor.NginxDockerOverview) ([]monitor.NginxDockerSite, error) {
	if v.Binding == nil || f.generation != v.Generation || f.revision != v.Binding.Revision || f.kind < 0 || f.kind >= len(siteManagedRouteKinds) {
		return nil, errSiteManagedTarget
	}
	sites := slices.Clone(v.Sites)
	id := f.id
	index := slices.IndexFunc(sites, func(s monitor.NginxDockerSite) bool { return s.ID == id })
	if id == "" {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		id = fmt.Sprintf("site-%x", random)
	} else if index < 0 {
		return nil, errSiteManagedTarget
	}
	site := monitor.NginxDockerSite{ID: id, Enabled: true, NginxManagedSite: monitor.NginxManagedSite{
		Names:  strings.FieldsFunc(f.names, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }),
		Routes: []monitor.NginxManagedRoute{{Path: strings.TrimSpace(f.route), Kind: siteManagedRouteKinds[f.kind], Target: strings.TrimSpace(f.dest)}},
	}}
	// Keep disabled drafts valid too; they otherwise contribute no directives.
	if _, _, _, err := monitor.RenderNginxDockerConfig([]monitor.NginxDockerSite{site}); err != nil {
		return nil, err
	}
	site.Enabled = f.enabled
	if index < 0 {
		sites = append(sites, site)
	} else {
		sites[index] = site
	}
	return sites, nil
}

func (a *App) siteManagedSiteTable(c *ui.Context, v *siteManagedView) {
	if !siteManagedAllows(v.status, monitor.NginxDockerSites) {
		return
	}
	snapshot := v.status.Binding
	current := func() bool { return v.current(a) && !v.busy && v.confirm == nil && v.status.Binding == snapshot }
	ui.Divider(c).FillWidth()
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.ServerSites()).Bold().Grow(1)
		ui.Button(c.Key("add-site"), locales.SiteManagedAddSite()).OnClick(func() {
			if current() {
				v.editor, v.message = newSiteManagedForm(v.status, nil), ""
			}
		})
	})
	for index, site := range v.status.Sites {
		ui.Row(c.Key(site.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			names := strings.Join(site.NginxManagedSite.Names, ", ")
			ui.Text(c, names).SingleLine().Tooltip(names).Grow(1).MinWidth(0)
			edit := newSiteManagedForm(v.status, &site)
			ui.Button(c.Key("edit"), locales.Edit()).Disabled(edit == nil).OnClick(func() {
				if current() {
					v.editor, v.message = edit, ""
				}
			})
			label := locales.SiteManagedEnableSite()
			if site.Enabled {
				label = locales.SiteManagedDisableSite()
			}
			ui.Button(c.Key("toggle"), label).OnClick(func() {
				if current() {
					sites := slices.Clone(v.status.Sites)
					sites[index].Enabled = !site.Enabled
					a.stageSiteManaged(v, monitor.NginxDockerSites, sites)
				}
			})
			ui.Button(c.Key("delete"), locales.Delete()).OnClick(func() {
				if current() {
					sites := slices.Delete(slices.Clone(v.status.Sites), index, index+1)
					a.stageSiteManaged(v, monitor.NginxDockerSites, sites)
				}
			})
		})
	}
}

func (a *App) siteManagedEdit(c *ui.Context, v *siteManagedView, f *siteManagedForm) {
	current := func() bool { return v.current(a) && v.editor == f && !v.busy && v.confirm == nil }
	ui.Column(c.Key("site-form")).FillWidth().Padding(10).Gap(7).Radius(6).Border(1, theme.Border).Children(func() {
		ui.TextInput(c.Key("names"), &f.names).FillWidth().Label(locales.SiteManagedDomains()).Placeholder(locales.SiteManagedDomains())
		ui.TextInput(c.Key("route"), &f.route).FillWidth().Label(locales.SiteManagedRoute()).Placeholder(locales.SiteManagedRoute())
		ui.Segmented(c.Key("kind"), &f.kind, locales.SiteStatic(), locales.SiteProxy(), locales.SiteManagedRedirect()).Label(locales.SiteManagedRouteKind())
		ui.TextInput(c.Key("dest"), &f.dest).FillWidth().Label(locales.SiteManagedDestination()).Placeholder(locales.SiteManagedDestination())
		widgets.Muted(c, locales.SiteManagedRouteNote()).FillWidth()
		ui.Checkbox(c.Key("enabled"), &f.enabled, locales.SiteYes())
		ui.Row(c).Gap(8).Children(func() {
			ui.Button(c.Key("cancel"), locales.Cancel()).OnClick(func() {
				if current() {
					v.editor, v.message = nil, ""
				}
			})
			ui.Button(c.Key("review"), locales.SiteManagedReview()).OnClick(func() {
				if !current() {
					return
				}
				sites, err := f.apply(v.status)
				if err != nil {
					v.message = locales.SiteManagedInvalid()
					return
				}
				a.stageSiteManaged(v, monitor.NginxDockerSites, sites)
				if v.confirm != nil {
					v.editor = nil
				}
			})
		})
	})
}
