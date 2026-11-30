package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/dockerhub"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerHubSource interface {
	Search(context.Context, string, int) ([]dockerhub.Repository, bool, error)
	Library(context.Context) ([]dockerhub.Repository, error)
	Tags(context.Context, dockerhub.Repository, string, int) ([]dockerhub.Tag, bool, error)
}

type dockerHubView struct {
	source    dockerHubSource
	library   []dockerhub.Repository
	libraryAt time.Time
	query     string
	term      string
	page      int
	next      bool
	results   dockerResourceLoad[[]dockerhub.Repository]
	table     dockerResourceTable
	tags      *dockerHubTags
}

func (a *App) requestDockerHub(s *Session, term string, page int) {
	view := &s.docker.images.hub
	if view.source == nil {
		view.source = dockerhub.New()
	}
	if view.results.request != nil {
		view.results.request.cancel()
	}
	view.term, view.page, view.next = term, page, false
	view.table.selected.Clear()
	view.results = dockerResourceLoad[[]dockerhub.Repository]{}
	if term == "" && !view.libraryAt.IsZero() && time.Since(view.libraryAt) < 24*time.Hour {
		view.results.rows, view.results.read = view.library, true
		return
	}
	ctx, cancel := dockerImgContext(s, 45*time.Second)
	request := &dockerResourceRequest{cancel: cancel}
	view.results.loading, view.results.request = true, request
	source := view.source
	go func() {
		defer cancel()
		var rows []dockerhub.Repository
		var next bool
		var err error
		if term == "" {
			rows, err = source.Library(ctx)
		} else {
			rows, next, err = source.Search(ctx, term, page)
		}
		rows = slices.DeleteFunc(rows, func(row dockerhub.Repository) bool {
			return !monitor.ValidImageTag("docker.io/"+row.Path()+":latest") || strings.Count(row.Path(), "/") != 1
		})
		a.post(func() {
			if view.results.request != request || !slices.Contains(a.sessions, s) {
				return
			}
			view.results = dockerResourceLoad[[]dockerhub.Repository]{rows: rows, read: err == nil, err: err}
			view.next = next
			if term == "" && err == nil {
				view.library, view.libraryAt = rows, time.Now()
			}
		})
	}()
}

func (a *App) dockerImgHub(c *ui.Context, s *Session) {
	view := &s.docker.images.hub
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if !a.settings.DockerHubSearch {
			ui.Row(c).FillWidth().Padding(4, 8).Children(func() { dockerImgModes(c, &s.docker.images) })
			overviewMessage(c, "container", locales.DockerImgXHubConsent(), func() {
				if ui.Button(c, locales.DockerImgXEnableHub()).Clicked() {
					a.changeSettings(func() { a.settings.DockerHubSearch = true })
				}
			})
			return
		}
		if !view.results.read && !view.results.loading && view.results.err == nil {
			a.requestDockerHub(s, "", 1)
		}
		a.dockerImgHubList(c, s, view)
		if s.docker.images.dialog == nil {
			a.dockerImgHubTags(c, s, view)
		}
	})
}

func (a *App) dockerImgHubList(c *ui.Context, s *Session, view *dockerHubView) {
	cols := []ui.TableColumn{
		{ID: "name", Title: locales.DockerImgXRepository(), MinWidth: 115, Sortable: true},
		resourceColumn("stars", locales.DockerImgXStars(), 58), resourceColumn("pulls", locales.DockerImgXPulls(), 87),
		resourceColumn("origin", locales.DockerImgXOrigin(), 72), resourceColumn("local", locales.DockerImgXLocal(), 99),
		{ID: "description", Title: locales.DockerImgXDescription(), MinWidth: 90, Sortable: true},
	}
	if a.dockerImgPanelWidth(c) < 620 {
		cols[0].MinWidth, cols[5].MinWidth = 90, 75
		cols[1].Width, cols[2].Width, cols[3].Width, cols[4].Width = 54, 73, 69, 76
	}
	var rows []dockerResourceRow
	byName := make(map[string]dockerhub.Repository, len(view.results.rows))
	local := make(map[string][]monitor.ImageRow)
	if page := &s.docker.images; page.loaded && page.client == s.client && page.tool == monitor.CmdOf(&s.overview.docker.d) {
		for _, row := range page.rows {
			if name := dockerHubImagePath(row); name != "" {
				local[name] = append(local[name], row)
			}
		}
	}
	for _, row := range view.results.rows {
		key := row.Path()
		if _, exists := byName[key]; exists {
			continue
		}
		byName[key] = row
		count := len(local[key])
		rows = append(rows, dockerResourceRow{key, row.Name, []string{
			row.Name, strconv.FormatInt(row.Stars, 10), strconv.FormatInt(row.Pulls, 10), dockerHubOrigin(row),
			locales.DockerImgXLocalTags(count), row.Description,
		}, map[string]int64{"stars": row.Stars, "pulls": row.Pulls, "local": int64(count)}})
	}
	if view.table.sort.Column != "" {
		rows = view.table.shown(rows, cols)
	}
	menu := func(m *ui.Menu, key string) {
		row := byName[key]
		reason := dockerImgReadyReason(s, false)
		if dockerImgItem(m, locales.DockerImgXChooseTag(), reason) {
			a.openDockerHubTags(s, view, row)
		}
		if dockerImgItem(m, locales.DockerImgRun(), reason) {
			a.dockerRunImage(s, "docker.io/"+key+":latest")
		}
		if m.Item(locales.DockerImgXHubPage()).Chosen() {
			c.OpenURL(row.URL())
		}
		tags := local[key]
		removeReason := locales.DockerImgXNotLocal()
		if len(tags) != 0 {
			removeReason = dockerImgRemoveReason(s, tags, false)
		}
		if dockerImgItem(m, locales.DockerImgXRemoveLocal(), removeReason) {
			a.openDockerImgDialog(s, imgRemove, tags)
		}
	}
	ui.Row(c.Key("hub-search")).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		dockerImgModes(c, &s.docker.images)
		input := ui.SearchField(c, &view.query).Grow(1).MinWidth(95).Placeholder(locales.DockerImgXSearch()).Label(locales.DockerImgXSearch())
		if ui.Button(c, locales.DockerImgXSearch()).Shrink(0).Clicked() || input.Submitted() {
			a.requestDockerHub(s, strings.TrimSpace(view.query), 1)
		}
		selected := ""
		for _, row := range rows {
			if view.table.selected.Has(row.key) {
				selected = row.key
				break
			}
		}
		reason := imgWhen(selected == "", locales.DockerImgXSelectImage())
		if reason == "" {
			reason = dockerImgReadyReason(s, false)
		}
		if ui.PrimaryButton(c, locales.DockerImgXChooseTag()).Disabled(reason != "").Tooltip(reason).Shrink(0).Clicked() {
			a.openDockerHubTags(s, view, byName[selected])
		}
		ui.Button(c, locales.DockerResManage()).Disabled(selected == "").Tooltip(imgWhen(selected == "", locales.DockerImgXSelectImage())).Shrink(0).Menu(func(m *ui.Menu) {
			if selected != "" {
				menu(m, selected)
			}
		})
	})
	ui.Row(c.Key("hub-status")).FillWidth().Padding(0, 8, 4).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		label := locales.DockerImgXRecommended()
		if view.term != "" {
			label = locales.DockerImgXResults(view.term)
		}
		widgets.Muted(c, label).FontSize(12).SingleLine().Grow(1).MinWidth(70).Tooltip(label)
		if view.term != "" || view.page > 1 {
			dockerHubPaging(c, view.page, view.next, view.results.loading, func(n int) { a.requestDockerHub(s, view.term, n) })
		}
		if ui.Button(c, locales.DockerImgXWebSearch()).Shrink(0).Clicked() {
			c.OpenURL(dockerhub.SearchURL(strings.TrimSpace(view.query)))
		}
		if ui.Button(c, locales.DockerImgXDisableHub()).Shrink(0).Clicked() {
			if view.results.request != nil {
				view.results.request.cancel()
			}
			view.results = dockerResourceLoad[[]dockerhub.Repository]{}
			view.query = ""
			a.changeSettings(func() { a.settings.DockerHubSearch = false })
		}
	})
	if view.results.err != nil {
		widgets.Muted(c, locales.DockerImgXHubError()).FontSize(12).Padding(4, 8)
	}
	resourceStatus(c, &view.results, func() { a.requestDockerHub(s, view.term, view.page) })
	view.table.draw(c, locales.DockerImgXOnline(), cols, rows, menu, func(key string) {
		if dockerImgReadyReason(s, false) == "" {
			a.openDockerHubTags(s, view, byName[key])
		}
	})
}

func dockerHubImagePath(row monitor.ImageRow) string {
	host, ref := monitor.ImageRegistryPath(row.Ref)
	if row.Untagged || host != "" && host != "docker.io" && host != "index.docker.io" {
		return ""
	}
	name, _, _ := strings.Cut(ref, ":")
	return (dockerhub.Repository{Name: name}).Path()
}

func dockerHubOrigin(row dockerhub.Repository) string {
	if row.Official {
		return locales.DockerImgXOfficial()
	}
	return locales.DockerImgXCommunity()
}

func dockerHubPaging(c *ui.Context, page int, next, loading bool, show func(int)) {
	if ui.Button(c, locales.DockerImgXPrevious()).Disabled(page <= 1 || loading).Clicked() {
		show(page - 1)
	}
	ui.Text(c, strconv.Itoa(page)).FontSize(12)
	if ui.Button(c, locales.DockerImgXNext()).Disabled(!next || loading).Clicked() {
		show(page + 1)
	}
}

type dockerHubTags struct {
	repo   dockerhub.Repository
	query  string
	filter string
	page   int
	next   bool
	load   dockerResourceLoad[[]dockerhub.Tag]
	table  dockerResourceTable
}

func (a *App) openDockerHubTags(s *Session, view *dockerHubView, repo dockerhub.Repository) {
	if view.tags != nil && view.tags.load.request != nil {
		view.tags.load.request.cancel()
	}
	tags := &dockerHubTags{repo: repo}
	view.tags = tags
	a.requestDockerHubTags(s, view, tags, "", 1)
}

func (a *App) requestDockerHubTags(s *Session, view *dockerHubView, tags *dockerHubTags, filter string, page int) {
	if tags.load.request != nil {
		tags.load.request.cancel()
	}
	ctx, cancel := dockerImgContext(s, 15*time.Second)
	request := &dockerResourceRequest{cancel: cancel}
	tags.table.selected.Clear()
	tags.filter, tags.page, tags.next = filter, page, false
	tags.load = dockerResourceLoad[[]dockerhub.Tag]{loading: true, request: request}
	source := view.source
	go func() {
		defer cancel()
		rows, next, err := source.Tags(ctx, tags.repo, filter, page)
		a.post(func() {
			if view.tags == tags && tags.load.request == request && slices.Contains(a.sessions, s) {
				tags.load = dockerResourceLoad[[]dockerhub.Tag]{rows: rows, read: err == nil, err: err}
				tags.next = next
			}
		})
	}()
}

func (a *App) dockerImgHubTags(c *ui.Context, s *Session, view *dockerHubView) {
	tags := view.tags
	if tags == nil {
		return
	}
	open := true
	ui.Modal(c.Key(tags), &open, func() {
		width, height := c.Size()
		ui.Column(c).Width(min(760, width-58)).Height(min(510, height-74)).Gap(8).Children(func() {
			ui.Text(c, locales.DockerImgXChooseTag()).FontSize(17).Bold()
			meta := locales.DockerImgXRepoMeta(dockerHubOrigin(tags.repo), strconv.FormatInt(tags.repo.Stars, 10), strconv.FormatInt(tags.repo.Pulls, 10))
			ui.Text(c, tags.repo.Name).Bold().SingleLine().FillWidth().Tooltip(tags.repo.Name)
			widgets.Muted(c, meta).FontSize(12).SingleLine().FillWidth().Tooltip(meta)
			if !tags.repo.Updated.IsZero() {
				widgets.Muted(c, locales.DockerImgXRepositoryUpdated(localTime(tags.repo.Updated))).FontSize(12).SingleLine()
			}
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				query := ui.SearchField(c, &tags.query).Label(locales.DockerImgXFindTag()).Placeholder(locales.DockerImgXFindTag()).Grow(1).MinWidth(100)
				if ui.Button(c, locales.DockerImgXSearch()).Clicked() || query.Submitted() {
					a.requestDockerHubTags(s, view, tags, strings.TrimSpace(tags.query), 1)
				}
				dockerHubPaging(c, tags.page, tags.next, tags.load.loading, func(n int) { a.requestDockerHubTags(s, view, tags, tags.filter, n) })
			})
			resourceStatus(c, &tags.load, func() { a.requestDockerHubTags(s, view, tags, tags.filter, tags.page) })
			cols := []ui.TableColumn{
				{ID: "tag", Title: locales.DockerImgXTag(), MinWidth: 90, Sortable: true},
				resourceColumn("updated", locales.DockerImgXUpdated(), 157), resourceColumn("size", locales.DockerSize(), 74),
				resourceColumn("platforms", locales.DockerImgXTagPlatforms(), 180), resourceColumn("digest", locales.DockerImgDigests(), 125),
			}
			var rows []dockerResourceRow
			for _, tag := range tags.load.rows {
				if !monitor.ValidImageTag("docker.io/" + tags.repo.Path() + ":" + tag.Name) {
					continue
				}
				rows = append(rows, dockerResourceRow{tag.Name, tag.Name, []string{tag.Name, localTime(tag.Updated), formatSize(tag.Size), strings.Join(tag.Platforms(), ", "), tag.Digest},
					map[string]int64{"updated": tag.Updated.Unix(), "size": tag.Size}})
			}
			if tags.table.sort.Column != "" {
				rows = tags.table.shown(rows, cols)
			}
			pick := func(name string) {
				for _, tag := range tags.load.rows {
					if tag.Name == name && dockerImgReadyReason(s, false) == "" {
						a.openDockerImgDialog(s, imgPull, nil)
						dialog := s.docker.images.dialog
						dialog.setRegistry(config.DockerRegistry{Address: "docker.io"})
						dialog.value = "docker.io/" + tags.repo.Path() + ":" + tag.Name
						dialog.hubPlatformChoices = tag.Platforms()
						open = false
						return
					}
				}
			}
			tags.table.draw(c, locales.DockerImgXChooseTag(), cols, rows, func(m *ui.Menu, name string) {
				if dockerImgItem(m, locales.DockerImgXUseTag(), dockerImgReadyReason(s, false)) {
					pick(name)
				}
			}, pick)
			selected := ""
			for _, row := range rows {
				if tags.table.selected.Has(row.key) {
					selected = row.key
					break
				}
			}
			reason := dockerImgReadyReason(s, false)
			if reason == "" && selected == "" {
				reason = locales.DockerImgXSelectTag()
			}
			if resourceButtons(c, &open, locales.DockerImgXUseTag(), reason) {
				pick(selected)
			}
		})
	})
	if !open {
		if tags.load.request != nil {
			tags.load.request.cancel()
		}
		view.tags = nil
	}
}
