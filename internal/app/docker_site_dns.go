package app

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func dockerSiteAddressHost(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

func dockerSiteDNSCommand(domain string) string {
	if !monitor.ValidSiteHost(domain) {
		return ""
	}
	return monitor.SystemCommand("getent", "ahosts", domain)
}

func dockerSiteDNSAddresses(output string) []string {
	var addresses []string
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			if ip, err := netip.ParseAddr(fields[0]); err == nil {
				addresses = append(addresses, ip.Unmap().String())
			}
		}
	}
	slices.Sort(addresses)
	return slices.Compact(addresses)
}

func (a *App) dockerSiteCheckDNS(w *dockerSiteWizard, domains []string) {
	s, dialog := w.s, w.dialog
	read := sitesReader(s)
	setup := dialog.body
	ctx, cancel := context.WithTimeout(systemContext(s), 15*time.Second)
	dialog.body, dialog.busy, dialog.cancel = nil, true, cancel
	dialog.failure, dialog.output = "", ""
	localLabel, remoteLabel, missing := locales.CertFromComputer(), locales.CertFromServer(), locales.DockerSiteDNSMissing()
	go func() {
		defer cancel()
		var results []string
		for _, domain := range domains {
			if ctx.Err() != nil {
				break
			}
			local := make(chan []string, 1)
			go func() {
				ips, _ := net.DefaultResolver.LookupHost(ctx, domain)
				local <- dockerSiteDNSAddresses(strings.Join(ips, "\n"))
			}()
			out, _, _ := read(ctx, dockerSiteDNSCommand(domain), nil, nil)
			line := func(label string, addresses []string) string {
				if len(addresses) == 0 {
					return label + " · " + missing
				}
				return label + " · " + strings.Join(addresses, ", ")
			}
			results = append(results, domain+"\n"+line(localLabel, <-local)+"\n"+line(remoteLabel, dockerSiteDNSAddresses(out)))
		}
		status := ctx.Err()
		a.post(func() {
			if a.dockerSite != w || w.dialog != dialog || !systemReady(s, dialog.client) {
				return
			}
			dialog.busy, dialog.cancel = false, nil
			dialog.output, dialog.failure = strings.Join(results, "\n\n"), systemError("", status)
			dialog.body = func(c *ui.Context, _ float32) {
				ui.Text(c, locales.DockerSiteDNSHint()).FillWidth()
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if ui.Button(c, locales.DockerSiteBack()).Clicked() {
						dialog.body, dialog.output, dialog.failure = setup, "", ""
					}
					if ui.Button(c, locales.CertCheck()).Clicked() {
						a.dockerSite = nil
						a.openPanelTab(s, tabSystem)
						a.openServerPage(s, serverSecSites)
						a.siteCheckDomain(s, domains[0])
					}
				})
			}
		})
	}()
}
