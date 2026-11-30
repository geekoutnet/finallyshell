package app

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/subscription"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (a *App) mihomoPreviewView(c *ui.Context, e *mihomoImport) {
	width, height := c.Size()
	busy := e.saving || e.work != nil
	picked, valid, counts := mihomoPreviewCounts(e)
	ui.Column(c).Width(min(840, width-60)).Height(min(490, height-60)).MinHeight(0).Gap(8).Children(func() {
		ui.Text(c, locales.MihomoPreviewTitle(e.name)).FontSize(17).Bold().SingleLine().Tooltip(e.name)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if ui.Button(c, locales.MihomoSelectAll()).Disabled(busy || len(picked) == valid).Clicked() {
				for i, status := range e.statuses {
					e.checked[i] = status != subscription.StatusInvalid
				}
			}
			if ui.Button(c, locales.MihomoClearSelection()).Disabled(busy || len(picked) == 0).Clicked() {
				clear(e.checked)
			}
			testing := e.mihomoPreviewTesting()
			if ui.Button(c, locales.MihomoTestPreview()).Disabled(busy || testing || valid == 0).Clicked() {
				a.testMihomoPreview(e)
			}
			if ui.Button(c, locales.MihomoSelectReachable()).Disabled(busy || testing || !e.mihomoPreviewTested()).Clicked() {
				e.pickReachable()
			}
			widgets.Muted(c, locales.MihomoPreviewCounts(counts[0], counts[1], counts[2], counts[3], counts[4])).FontSize(12)
		})
		a.mihomoPreviewTable(c, e, busy)
		if e.problem != "" {
			ui.Text(c, e.problem).TextColor(theme.Danger).FontSize(12).FillWidth()
		}
		if !e.verified {
			a.mihomoPreviewValidation(c, e)
		} else if valid == 0 {
			widgets.Muted(c, locales.MihomoNoEntries()).FontSize(12)
		}
		if e.kind == config.MihomoURL {
			mode := locales.MihomoFollowPicked()
			if valid > 0 && len(picked) == valid {
				mode = locales.MihomoFollowAll()
			}
			widgets.Muted(c, mode).FontSize(12).FillWidth()
			if e.auto && strings.TrimSpace(e.hours) == "" {
				minutes, _ := e.intervalMinutes()
				if minutes == 0 {
					minutes = mihomoDefaultHours * 60
				}
				widgets.Muted(c, locales.MihomoIntervalEffective(minutes/60)).FontSize(12).FillWidth()
			}
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			widgets.Muted(c, locales.MihomoImportSelectedCount(len(picked), valid)).FontSize(12)
			ui.Spacer(c)
			if ui.Button(c, locales.Cancel()).Disabled(e.saving).Clicked() {
				a.dismissMihomoImport()
			}
			if ui.PrimaryButton(c, locales.MihomoImportSelected()).Disabled(busy || !e.verified || len(picked) == 0).Clicked() {
				chosen, available, _ := mihomoPreviewCounts(e)
				a.saveMihomoImport(e, chosen, available)
			}
		})
	})
}

func mihomoPreviewCounts(e *mihomoImport) (picked []int, valid int, counts [5]int) {
	for i, status := range e.statuses {
		counts[status]++
		if status != subscription.StatusInvalid {
			valid++
			if e.checked[i] {
				picked = append(picked, i)
			}
		}
	}
	return
}

func (a *App) mihomoPreviewTable(c *ui.Context, e *mihomoImport, busy bool) {
	width, _ := c.Size()
	columns := []ui.TableColumn{
		{ID: "pick", Width: 42, Fixed: true},
		{ID: "name", Title: locales.MihomoName(), MinWidth: 106},
		{ID: "type", Title: locales.MihomoType(), Width: 63, MinWidth: 46},
		{ID: "server", Title: locales.MihomoServer(), MinWidth: 103},
		{ID: "delay", Title: locales.MihomoDelay(), Width: 93, MinWidth: 72},
		{ID: "status", Title: locales.MihomoStatus(), Width: min(300, width*0.32), MinWidth: 180},
	}
	e.list.Label = func(row int) string { return e.result.Entries[row].Name }
	ui.Table(c, &e.list, columns, len(e.statuses), func(row, col int) {
		entry := e.result.Entries[row]
		status := e.statuses[row]
		text, color := "", theme.Text
		switch columns[col].ID {
		case "pick":
			ui.Checkbox(c, &e.checked[row], "").Label(locales.MihomoPickEntry(entry.Name)).
				Disabled(busy || status == subscription.StatusInvalid)
			return
		case "name":
			text = entry.Name
		case "type":
			text = entry.Type
		case "server":
			text = mihomoEntryAddress(entry)
		case "delay":
			if e.tests != nil && e.tests.results[row] != nil {
				mihomoDelayCell(c, e.tests.results[row])
			} else if status != subscription.StatusInvalid {
				mihomoDelayCell(c, nil)
			}
			return
		case "status":
			text, color = mihomoPreviewStatus(status, entry.Problem)
		}
		ui.Text(c, text).SingleLine().MinWidth(0).TextColor(color).Tooltip(text)
	}).Grow(1).MinHeight(0).Border(1, theme.Border)
}

func mihomoPreviewStatus(status subscription.Status, problem string) (string, ui.Color) {
	switch status {
	case subscription.StatusSame:
		return locales.MihomoSame(), theme.TextMuted
	case subscription.StatusChanged:
		return locales.MihomoChanged(), colors.warningText
	case subscription.StatusExcluded:
		return locales.MihomoExcluded(), theme.TextMuted
	case subscription.StatusInvalid:
		return locales.MihomoInvalidEntry(mihomoEntryProblem(problem)), theme.Danger
	default:
		return locales.MihomoNew(), theme.Success
	}
}

var mihomoProblemField = regexp.MustCompile(`(?i)\b(dialerProxy|proxySettings|tcpSettings|tlsSettings|realitySettings|streamSettings|wsSettings|grpcSettings|xhttpSettings|httpSettings|sockopt|mux|fragment|stream|network|security|outbounds|obfs|plugin|cipher|server|port|auth|uuid|username|password)\b`)

func mihomoEntryProblem(problem string) string {
	if problem == mihomoRejectedEntry {
		return locales.MihomoRejectedEntry()
	}
	switch lower := strings.ToLower(problem); {
	case strings.Contains(lower, "transport"):
		return locales.MihomoReasonTransport()
	case strings.Contains(lower, "scheme"), strings.Contains(lower, "protocol"), strings.Contains(lower, "proxy type"):
		return locales.MihomoReasonProtocol()
	case strings.Contains(lower, "provider"):
		return locales.MihomoReasonProvider()
	default:
		if field := mihomoProblemField.FindString(problem); field != "" {
			return locales.MihomoReasonField(field)
		}
		if strings.Contains(lower, "invalid") || strings.Contains(lower, "malformed") || strings.Contains(lower, "missing") {
			return locales.MihomoReasonMalformed()
		}
		return locales.MihomoEntryUnsupported()
	}
}

func (a *App) mihomoPreviewValidation(c *ui.Context, e *mihomoImport) {
	if e.work != nil {
		widgets.Muted(c, locales.MihomoCheckingEntries()).FontSize(12)
		return
	}
	if !a.mihomoKernelAvailable() || a.mihomo.mgr.kernelJob != nil {
		widgets.Muted(c, locales.MihomoPreviewNeedsKernel()).FontSize(12).FillWidth()
		a.mihomoKernelControls(c)
		return
	}
	if ui.Button(c, locales.MihomoCheckEntries()).Clicked() {
		e.problem = ""
		a.prepareMihomoPreview(e)
	}
}

func (a *App) mihomoProviderQuestion(c *ui.Context, urls []string, problem string, skip, cancel, accept func()) {
	_, height := c.Size()
	ui.Column(c).Width(500).MaxWidthPercent(95).Gap(10).Children(func() {
		ui.Text(c, locales.MihomoProviderTitle()).FontSize(17).Bold()
		ui.Text(c, locales.MihomoProviderBody()).FillWidth()
		hosts := slices.Sorted(maps.Values(mihomoProviderOrigins(urls)))
		ui.Scroll(c).FillWidth().MaxHeight(min(150, height/3)).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Background(colors.note).Children(func() {
				for _, host := range hosts {
					ui.Text(c, host).FillWidth()
				}
			})
		})
		if problem != "" {
			ui.Text(c, problem).TextColor(theme.Danger).FillWidth()
			if !a.mihomoKernelAvailable() {
				a.mihomoKernelControls(c)
			}
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if skip != nil && ui.Button(c, locales.MihomoSkipProviders()).Clicked() {
				skip()
			}
			if ui.Button(c, locales.Cancel()).Clicked() {
				cancel()
			}
			if ui.PrimaryButton(c, locales.MihomoFetchProviders()).Clicked() {
				accept()
			}
		})
	})
}

func (a *App) loadMihomoImportProviders(e *mihomoImport, accepted bool) {
	addresses := e.providers
	e.providers = nil
	e.problem = ""
	if !accepted {
		a.prepareMihomoPreview(e)
		return
	}
	if e.via == config.MihomoViaNode && !a.mihomoKernelAvailable() {
		e.problem = locales.MihomoKernelNeeded()
		e.providers = addresses
		return
	}
	client, err := a.mihomoHTTPClient(e.via, e.viaNode)
	if err != nil {
		e.problem = mihomoRefreshErrorText(mihomoDownloadProblem(err))
		e.providers = addresses
		return
	}
	ctx, cancel := context.WithCancel(a.mihomo.mgr.life)
	e.work = cancel
	result := cloneMihomoResult(e.result)
	go func() {
		defer cancel()
		defer client.CloseIdleConnections()
		err := fetchMihomoProviders(ctx, client, result, addresses)
		a.post(func() {
			if a.mihomo.mgr.importing != e || a.mihomo.mgr.life.Err() != nil {
				return
			}
			e.work = nil
			if err != nil {
				e.problem = locales.MihomoProviderFailed()
			} else {
				e.result = result
				e.approved = slices.Sorted(maps.Keys(mihomoProviderOrigins(addresses)))
			}
			a.prepareMihomoPreview(e)
		})
	}()
}

var errMihomoProvider = errors.New("provider request requires confirmation")

func fetchMihomoProviders(ctx context.Context, client *http.Client, r *subscription.Result, addresses []string) error {
	origins := mihomoProviderOrigins(addresses)
	for _, address := range addresses {
		if mihomoHTTPURL(address) == nil {
			return errMihomoProvider
		}
	}
	restricted := *client
	restricted.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || mihomoHTTPURL(req.URL.String()) == nil || origins[mihomoProviderOrigin(req.URL)] == "" {
			return errMihomoProvider
		}
		return nil
	}
	return subscriptionFetchProviders(ctx, &restricted, r, addresses)
}
