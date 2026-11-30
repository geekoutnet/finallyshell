package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

var (
	subscriptionFetch          = subscription.Fetch
	parseImport                = subscription.Parse
	subscriptionFetchProviders = subscription.FetchProviders
	subscriptionPreview        = subscription.Preview
	importNodes                = subscription.Import
)

const (
	mihomoImportLimit  = 16 << 20
	mihomoDefaultHours = 24
	// Bound the conversion from saved minutes to time.Duration as well as
	// the value offered in the form.
	mihomoMaxHours = int((1<<63 - 1) / time.Hour)
)

type mihomoImport struct {
	kind                         config.MihomoSourceKind
	name, address, path, content string
	auto                         bool
	hours                        string
	via                          config.MihomoVia
	viaNode                      string
	sourceID                     string
	edit                         bool
	problem                      string
	work                         context.CancelFunc
	saving                       bool
	result                       *subscription.Result
	providers                    []string
	approved                     []string
	verified                     bool
	verifiedKernel               *mihomo.Kernel
	statuses                     []subscription.Status
	checked                      []bool
	list                         ui.ListState
	// tests are the preview's delay tests (mihomo_preview_delay.go).
	tests *mihomoPreviewTests
	// savedAddress is the edited subscription's URL as it was.
	savedAddress string
}

func mihomoSourceSecret(id string) string    { return "mihomo/source/" + id }
func mihomoProvidersSecret(id string) string { return "mihomo/providers/" + id }

func (a *App) beginMihomoImport(kind config.MihomoSourceKind) {
	a.mihomo.mgr.message = ""
	a.mihomo.mgr.importing = &mihomoImport{kind: kind}
}

func (a *App) editMihomoSource(src *config.MihomoSource) {
	a.mihomo.mgr.message = ""
	e := &mihomoImport{kind: src.Kind, sourceID: src.ID, edit: true, name: src.Name, via: src.Via,
		viaNode: src.ViaNode, auto: src.AutoRefresh}
	if src.Interval > 0 {
		e.hours = strconv.FormatFloat(float64(src.Interval)/60, 'f', -1, 64)
	}
	if src.Kind == config.MihomoURL {
		if address, found, err := a.plat.SecretGet(mihomoSourceSecret(src.ID)); err == nil && found {
			e.address, e.savedAddress = address, address
		}
	}
	a.mihomo.mgr.importing = e
}

func (a *App) dismissMihomoImport() {
	m := &a.mihomo.mgr
	if e := m.importing; e != nil && !e.saving {
		if e.work != nil {
			e.work()
		}
		a.stopMihomoPreviewTests(e)
		m.importing = nil
	}
}

func (a *App) mihomoImportView(c *ui.Context) {
	e := a.mihomo.mgr.importing
	if e == nil {
		return
	}
	open := true
	ui.Modal(c.Key("mihomo-import"), &open, func() {
		switch {
		case len(e.providers) != 0:
			a.mihomoProviderQuestion(c, e.providers, e.problem, func() { a.loadMihomoImportProviders(e, false) },
				a.dismissMihomoImport, func() { a.loadMihomoImportProviders(e, true) })
		case e.work != nil && e.checked == nil && e.result != nil:
			ui.Column(c).Width(420).Gap(10).Children(func() {
				ui.Text(c, locales.MihomoReading()).FillWidth()
				if ui.Button(c, locales.Cancel()).AlignSelf(ui.End).Clicked() {
					a.dismissMihomoImport()
				}
			})
		case e.result != nil:
			a.mihomoPreviewView(c, e)
		default:
			a.mihomoImportForm(c, e, &open)
		}
	})
	if !open {
		a.dismissMihomoImport()
	}
}

func (a *App) mihomoImportForm(c *ui.Context, e *mihomoImport, open *bool) {
	_, height := c.Size()
	title := locales.MihomoImport()
	if e.edit {
		title = locales.MihomoSourceSettings()
	} else if e.kind == config.MihomoURL {
		title = locales.MihomoAddSubscription()
	}
	ui.Column(c).Width(500).MaxWidthPercent(95).Gap(10).Children(func() {
		ui.Text(c, title).FontSize(17).Bold()
		ui.Scroll(c).FillWidth().MaxHeight(max(220, height-135)).Children(func() {
			ui.Column(c).FillWidth().Gap(9).Padding(0, 10, 0, 0).Children(func() {
				busy := e.work != nil
				ui.Field(c, locales.MihomoName(), func() {
					ui.TextInput(c, &e.name).Label(locales.MihomoName()).FillWidth().Disabled(busy)
				})
				if e.kind == config.MihomoURL {
					// Shown as it is, to read and edit; it is kept in the
					// credential store, not in mihomo.json.
					ui.Field(c, locales.MihomoURL(), func() {
						ui.TextInput(c, &e.address).Label(locales.MihomoURL()).FillWidth().Disabled(busy)
					})
					ui.Checkbox(c, &e.auto, locales.MihomoAutoRefresh()).Disabled(busy)
					if e.auto {
						ui.Field(c, locales.MihomoInterval(), func() {
							ui.TextInput(c, &e.hours).Label(locales.MihomoInterval()).Width(114).Disabled(busy)
						}).Description(e.intervalHint())
					}
					if !e.edit {
						widgets.Muted(c, locales.MihomoModeHint()).FontSize(12).FillWidth()
					}
				} else {
					a.mihomoImportContents(c, e)
				}
				a.mihomoViaForm(c, e)
				if e.problem != "" {
					aiStatus(c, e.problem, true)
				}
				if e.via == config.MihomoViaNode && !a.mihomoKernelAvailable() {
					a.mihomoKernelControls(c)
				}
			})
		})
		ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if e.work != nil {
				ui.Spinner(c).Size(14, 14)
				widgets.Muted(c, locales.MihomoReading())
				ui.Spacer(c)
			}
			if ui.Button(c, locales.Cancel()).Clicked() {
				*open = false
			}
			if e.edit {
				if ui.PrimaryButton(c, locales.Save()).Clicked() {
					a.saveMihomoSourceEdit(e)
				}
			} else if ui.PrimaryButton(c, locales.MihomoPreview()).Disabled(e.work != nil).Clicked() {
				a.loadMihomoImport(e)
			}
		})
	})
}

func (a *App) mihomoImportContents(c *ui.Context, e *mihomoImport) {
	element := mihomoSourceKind(e.kind)
	if ui.Select(c, &element, []string{locales.MihomoPaste(), locales.MihomoFile()}).Label(locales.MihomoSource()).Disabled(e.work != nil).Changed() {
		e.kind = config.MihomoPaste
		if element == locales.MihomoFile() {
			e.kind = config.MihomoFile
		}
	}
	if e.kind == config.MihomoPaste {
		ui.TextArea(c, &e.content).Label(locales.MihomoPaste()).Placeholder(locales.MihomoPasteHint()).
			FillWidth().Height(112).Disabled(e.work != nil)
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if ui.Button(c, locales.MihomoChooseFile()).Disabled(e.work != nil).Clicked() {
			a.chooseMihomoImportFile(e)
		}
		if e.path != "" {
			ui.Text(c, filepath.Base(e.path)).SingleLine().MinWidth(0).Shrink(1)
		}
	})
}

func (a *App) chooseMihomoImportFile(e *mihomoImport) {
	title := locales.MihomoChooseFile()
	go func() {
		path, err := a.plat.OpenFile(windowMihomo, title, "")
		a.post(func() {
			if a.mihomo.mgr.importing != e {
				return
			}
			if err != nil {
				e.problem = locales.MihomoReadFailed()
			} else if path != "" {
				e.path, e.problem = path, ""
			}
		})
	}()
}

func (a *App) mihomoViaForm(c *ui.Context, e *mihomoImport) {
	modes := []config.MihomoVia{config.MihomoViaDirect, config.MihomoViaSystem, config.MihomoViaNode}
	labels := []string{locales.MihomoDirect(), locales.MihomoSystemProxy(), locales.MihomoViaNode()}
	label := labels[max(0, slices.Index(modes, e.via))]
	ui.Field(c, locales.MihomoDownloadVia(), func() {
		if ui.Select(c, &label, labels).Label(locales.MihomoDownloadVia()).FillWidth().Disabled(e.work != nil).Changed() {
			e.via = modes[max(0, slices.Index(labels, label))]
		}
	})
	if e.via != config.MihomoViaNode {
		return
	}
	labels, ids := []string{locales.MihomoChooseNode()}, []string{""}
	label = labels[0]
	for _, n := range a.mihomo.store.Nodes {
		if n.Gone {
			continue
		}
		name := a.mihomoNodeLabel(n)
		unique := name
		for i := 2; slices.Contains(labels, unique); i++ {
			unique = name + " (" + strconv.Itoa(i) + ")"
		}
		labels, ids = append(labels, unique), append(ids, n.ID)
		if n.ID == e.viaNode {
			label = unique
		}
	}
	ui.Field(c, locales.MihomoViaNode(), func() {
		if ui.Select(c, &label, labels).Label(locales.MihomoViaNode()).FillWidth().Disabled(e.work != nil).Changed() {
			e.viaNode = ids[max(0, slices.Index(labels, label))]
		}
	})
}

func (e *mihomoImport) intervalMinutes() (int, bool) {
	if hours := strings.TrimSpace(e.hours); hours != "" {
		value, err := strconv.ParseFloat(hours, 64)
		if err != nil || !(value >= 1 && value <= float64(mihomoMaxHours)) {
			return 0, false
		}
		return int(value*60 + 0.5), true
	}
	if e.result != nil && e.result.Interval > 0 {
		return min(e.result.Interval, mihomoMaxHours) * 60, true
	}
	return 0, true
}

func (e *mihomoImport) intervalHint() string {
	if e.edit {
		return locales.MihomoIntervalDefault()
	}
	return locales.MihomoIntervalHint()
}

func (a *App) mihomoSourceFromForm(e *mihomoImport) (*config.MihomoSource, bool) {
	source := &config.MihomoSource{ID: e.sourceID, Kind: e.kind, Name: strings.TrimSpace(e.name),
		Via: e.via, AutoRefresh: e.kind == config.MihomoURL && e.auto}
	if source.Name == "" {
		e.problem = locales.MihomoNameRequired()
		return nil, false
	}
	if source.Kind == config.MihomoURL {
		var ok bool
		if source.Interval, ok = e.intervalMinutes(); !ok {
			e.problem = locales.MihomoIntervalInvalid()
			return nil, false
		}
	}
	if source.Via == config.MihomoViaNode {
		node := a.mihomo.store.Node(e.viaNode)
		if node == nil || node.Gone {
			e.problem = locales.MihomoChooseNode()
			return nil, false
		}
		source.ViaNode = node.ID
	}
	e.problem = ""
	return source, true
}

func (a *App) saveMihomoSourceEdit(e *mihomoImport) {
	form, valid := a.mihomoSourceFromForm(e)
	if !valid {
		return
	}
	address := strings.TrimSpace(e.address)
	changed := false
	if e.kind == config.MihomoURL {
		if mihomoHTTPURL(address) == nil {
			e.problem = locales.MihomoURLInvalid()
			return
		}
		changed = address != e.savedAddress
	}
	next := cloneMihomoStore(a.mihomo.store)
	src := next.Source(e.sourceID)
	if src == nil {
		a.dismissMihomoImport()
		return
	}
	src.Name, src.AutoRefresh, src.Interval = form.Name, form.AutoRefresh, form.Interval
	src.Via, src.ViaNode = form.Via, form.ViaNode
	if changed && a.plat.SecretSet(mihomoSourceSecret(src.ID), address) != nil {
		e.problem = locales.MihomoSaveFailed()
		return
	}
	if a.saveMihomoStore(next) != nil {
		e.problem = locales.MihomoSaveFailed()
		return
	}
	a.cancelMihomoRefresh(src.ID)
	a.scheduleMihomoRefresh()
	a.dismissMihomoImport()
	// A new URL is fetched at once: its nodes follow the source's mode, as
	// a refresh does.
	if saved := a.mihomo.store.Source(src.ID); changed && saved != nil {
		a.startMihomoRefresh(saved, false)
	}
}

func (a *App) loadMihomoImport(e *mihomoImport) {
	if _, valid := a.mihomoSourceFromForm(e); !valid {
		return
	}
	kind, address, path, content := e.kind, strings.TrimSpace(e.address), e.path, e.content
	switch kind {
	case config.MihomoURL:
		if mihomoHTTPURL(address) == nil {
			e.problem = locales.MihomoURLInvalid()
			return
		}
	case config.MihomoFile:
		if path == "" {
			e.problem = locales.MihomoChooseFile()
			return
		}
	case config.MihomoPaste:
		if strings.TrimSpace(content) == "" {
			e.problem = locales.MihomoPasteHint()
			return
		}
	}
	if kind == config.MihomoURL && e.via == config.MihomoViaNode && !a.mihomoKernelAvailable() {
		e.problem = locales.MihomoKernelNeeded()
		return
	}
	var client *http.Client
	if kind == config.MihomoURL {
		var err error
		if client, err = a.mihomoHTTPClient(e.via, e.viaNode); err != nil {
			e.problem = mihomoRefreshErrorText(mihomoDownloadProblem(err))
			return
		}
	}
	ctx, cancel := context.WithCancel(a.mihomo.mgr.life)
	e.work = cancel
	read := func(sourceID string, lookupErr error) {
		defer cancel()
		var result *subscription.Result
		var err error
		problem := ""
		switch {
		case lookupErr != nil:
			problem = mihomoRefreshCredentials
		case kind == config.MihomoURL:
			defer client.CloseIdleConnections()
			result, err = subscriptionFetch(ctx, client, address)
			if err != nil {
				problem = mihomoDownloadProblem(err)
			}
		case kind == config.MihomoFile:
			result, err = readMihomoImport(path)
		default:
			if len(content) > mihomoImportLimit {
				err = errMihomoImportSize
			} else {
				result, err = parseImport([]byte(content))
			}
		}
		a.post(func() {
			if a.mihomo.mgr.importing != e || a.mihomo.mgr.life.Err() != nil {
				return
			}
			e.work = nil
			if problem != "" {
				e.problem = mihomoRefreshErrorText(problem)
			} else if errors.Is(err, errMihomoImportSize) {
				e.problem = locales.MihomoImportTooLarge()
			} else if err != nil || result == nil {
				e.problem = locales.MihomoReadFailed()
			} else {
				a.stopMihomoPreviewTests(e) // its entries are another result's
				e.sourceID, e.result, e.content = sourceID, result, ""
				a.cancelMihomoRefresh(sourceID)
				e.providers = slices.Clone(result.Providers)
				if len(e.providers) == 0 {
					a.prepareMihomoPreview(e)
				}
			}
		})
	}
	if kind != config.MihomoURL {
		go read("", nil)
		return
	}
	var ids []string
	for _, src := range a.mihomo.store.Sources {
		if src.Kind == config.MihomoURL {
			ids = append(ids, src.ID)
		}
	}
	a.secrets.queue.do(func() {
		for _, id := range ids {
			stored, found, err := a.plat.SecretGet(mihomoSourceSecret(id))
			if err != nil || found && stored == address {
				if err != nil {
					id = ""
				}
				go read(id, err)
				return
			}
			if ctx.Err() != nil {
				return
			}
		}
		go read("", nil)
	})
}

var errMihomoImportSize = errors.New("mihomo import exceeds the size limit")

func readMihomoImport(path string) (*subscription.Result, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, mihomoImportLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > mihomoImportLimit {
		return nil, errMihomoImportSize
	}
	return parseImport(data)
}

func (a *App) prepareMihomoPreview(e *mihomoImport) {
	if e.work != nil || e.verified || e.result == nil || len(e.providers) != 0 {
		return
	}
	if e.checked == nil {
		a.setMihomoPreview(e, nil)
	}
	if !mihomoHasEntries(e.result) {
		e.verified = true
		return
	}
	kernel := a.mihomo.kernel
	path, err := mihomoKernelPath(kernel)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.mihomo.mgr.life)
	e.work = cancel
	result := cloneMihomoResult(e.result)
	checkLocal := a.mihomo.checkLocal
	go func() {
		defer cancel()
		err := mihomoCheckSelectedKernel(checkLocal)
		if err == nil {
			err = checkMihomoEntries(ctx, path, result)
		}
		a.post(func() {
			if a.mihomo.mgr.importing != e || a.mihomo.mgr.life.Err() != nil {
				return
			}
			e.work = nil
			if err != nil {
				e.problem = mihomoKernelErrorText(err)
				return
			}
			previous := e.checked
			a.stopMihomoPreviewTests(e) // its entries are another result's
			e.result, e.verified, e.verifiedKernel = result, true, kernel
			a.setMihomoPreview(e, previous)
		})
	}()
}

func (a *App) setMihomoPreview(e *mihomoImport, previous []bool) {
	statuses := subscriptionPreview(a.mihomo.store, a.mihomo.store.Source(e.sourceID), e.result)
	e.statuses = make([]subscription.Status, len(e.result.Entries))
	copy(e.statuses, statuses)
	e.checked = make([]bool, len(e.statuses))
	for i, entry := range e.result.Entries {
		if !entry.OK() {
			e.statuses[i] = subscription.StatusInvalid
		}
		e.checked[i] = e.statuses[i] != subscription.StatusInvalid && e.statuses[i] != subscription.StatusExcluded
		if i < len(previous) {
			e.checked[i] = previous[i] && e.statuses[i] != subscription.StatusInvalid
		}
	}
}

func (a *App) saveMihomoImport(e *mihomoImport, picked []int, valid int) {
	if !e.verified || e.saving || len(picked) == 0 {
		return
	}
	if e.verifiedKernel != a.mihomo.kernel {
		e.verified = false
		a.prepareMihomoPreview(e)
		return
	}
	source, ok := a.mihomoSourceFromForm(e)
	if !ok {
		return
	}
	source.Mode = config.MihomoPicked
	if len(picked) == valid {
		source.Mode = config.MihomoAll
	}
	existing := a.mihomo.store.Source(source.ID) != nil
	if !existing {
		source.ID = config.NewMihomoSourceID()
	}
	e.saving = true
	finish := func(err error) {
		e.saving = false
		if err != nil {
			e.problem = locales.MihomoCredentialFailed()
			return
		}
		if a.mihomo.mgr.life.Err() != nil {
			if source.Kind == config.MihomoURL && !existing {
				a.deleteMihomoSourceSecrets(source.ID)
			}
			return
		}
		next := cloneMihomoStore(a.mihomo.store)
		if src := next.Source(source.ID); src != nil {
			src.Name, src.Mode, src.AutoRefresh, src.Interval = source.Name, source.Mode, source.AutoRefresh, source.Interval
			src.Via, src.ViaNode = source.Via, source.ViaNode
			source = src
		}
		source.UpdatedAt = a.mihomo.mgr.time()
		source.TriedAt, source.Error, source.Usage = source.UpdatedAt, "", e.result.Usage
		merged := importNodes(next, source, e.result, picked)
		if a.saveMihomoStore(next) != nil {
			e.problem = locales.MihomoSaveFailed()
			if source.Kind == config.MihomoURL && !existing {
				a.deleteMihomoSourceSecrets(source.ID)
			}
			return
		}
		a.cancelMihomoRefresh(source.ID)
		for _, node := range merged.Updated {
			a.forgetMihomoDelay(node.ID)
		}
		m := &a.mihomo.mgr
		a.stopMihomoPreviewTests(e)
		m.source, m.query, m.importing = source.ID, "", nil
		m.selected.Clear()
		a.scheduleMihomoRefresh()
		a.redraw()
	}
	if source.Kind != config.MihomoURL {
		finish(nil)
		return
	}
	id, address, approved := source.ID, strings.TrimSpace(e.address), slices.Clone(e.approved)
	life := a.mihomo.mgr.life
	a.secrets.queue.do(func() {
		if life.Err() != nil {
			return
		}
		var err error
		if !existing {
			err = a.plat.SecretSet(mihomoSourceSecret(id), address)
		}
		if err == nil && len(approved) != 0 {
			err = a.rememberMihomoProviders(id, approved)
			if err != nil && !existing {
				_ = a.plat.SecretDelete(mihomoSourceSecret(id))
			}
		}
		if life.Err() != nil && !existing && err == nil {
			_ = a.plat.SecretDelete(mihomoSourceSecret(id))
			_ = a.plat.SecretDelete(mihomoProvidersSecret(id))
			return
		}
		a.post(func() { finish(err) })
	})
}

func (a *App) rememberMihomoProviders(id string, origins []string) error {
	data, err := json.Marshal(origins)
	if err != nil {
		return err
	}
	return a.plat.SecretSet(mihomoProvidersSecret(id), string(data))
}

func (a *App) deleteMihomoSourceSecrets(id string) {
	a.secrets.queue.do(func() {
		err := errors.Join(a.plat.SecretDelete(mihomoSourceSecret(id)), a.plat.SecretDelete(mihomoProvidersSecret(id)))
		if err != nil {
			a.post(func() { a.mihomo.mgr.message = locales.MihomoCredentialDeleteFailed() })
		}
	})
}

func cloneMihomoStore(store *config.MihomoStore) *config.MihomoStore {
	next := *store
	next.Sources = make([]*config.MihomoSource, len(store.Sources))
	for i, source := range store.Sources {
		copy := *source
		copy.Excluded = slices.Clone(source.Excluded)
		next.Sources[i] = &copy
	}
	next.Nodes = make([]*config.MihomoNode, len(store.Nodes))
	for i, node := range store.Nodes {
		next.Nodes[i] = node.Clone()
	}
	return &next
}

func (a *App) saveMihomoStore(next *config.MihomoStore) error {
	before := a.mihomo.store
	a.mihomo.store = next
	if err := a.saveMihomo(); err != nil {
		a.mihomo.store = before
		return err
	}
	return nil
}

func (m *mihomoMgrState) time() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}
