package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/subscription"
	"finallyshell/locales"
)

func TestMihomoWindowScreenshots(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			fakeMihomoValidation(t)
			fakeMihomoImport(t, func([]int) {})
			fixtureAddress := "https://subscriptions.example.org/screenshot-fixture"
			replaceMihomoTestFunc(t, &subscriptionFetch, func(context.Context, *http.Client, string) (*subscription.Result, error) {
				return &subscription.Result{Interval: 12, Entries: []*subscription.Entry{
					mihomoTestEntry("Tokyo 01", "tokyo.example.org"),
					mihomoTestEntry("Osaka", "osaka.example.org"),
					mihomoTestEntry("Taipei", "taipei.example.org"),
					{Name: "Singapore beta", Problem: "unsupported transport"},
				}}, nil
			})
			a, p, tt := openMihomoTestWindow(t)
			p.SetLocale(lang)
			a.mihomo.store = mihomoTestStore()
			src := a.mihomo.store.Sources[0]
			src.AutoRefresh, src.Interval = true, 12*60
			a.mihomo.mgr.now = func() time.Time { return src.UpdatedAt.Add(time.Hour) }
			a.mihomo.mgr.jitter = func() time.Duration { return time.Minute }
			a.mihomo.mgr.delays = map[string]*mihomoDelayTest{
				"n-tokyo":    {delay: 62 * time.Millisecond, at: src.UpdatedAt},
				"n-hongkong": {delay: 340 * time.Millisecond, at: src.UpdatedAt},
				"n-lab":      {err: context.DeadlineExceeded, at: src.UpdatedAt},
			}
			s := demoSession(a, "Example host", "203.0.113.10")
			s.Host.Proxy = &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: "n-tokyo"}
			if p.SecretSet(mihomoSourceSecret(src.ID), fixtureAddress) != nil {
				t.Fatal("could not prepare the credential fixture")
			}
			tt.Frame()
			saveShot(t, tt, "mihomo-window-"+lang+".png")

			mihomoClick(t, tt, locales.MihomoAddSubscription())
			form := a.mihomo.mgr.importing
			form.name, form.address, form.auto = "East Asia", fixtureAddress, true
			mihomoClick(t, tt, locales.MihomoPreview())
			p.until(t, "verified preview", func() bool { return form.verified })
			tt.Frame()
			saveShot(t, tt, "mihomo-preview-"+lang+".png")
			mihomoClick(t, tt, locales.Cancel())

			mihomoClick(t, tt, "Tokyo 01")
			mihomoClick(t, tt, locales.MihomoDeleteAction())
			if !tt.HasText(locales.MihomoDeleteImpact(1, 1)) {
				t.Fatal("screenshot confirmation is missing its impact text")
			}
			saveShot(t, tt, "mihomo-delete-"+lang+".png")
			mihomoClick(t, tt, locales.Cancel())

			tt.SetSize(720, 420)
			tt.Frame()
			if settings, ok := tt.Find(locales.MihomoSettings()); !ok || settings.X+settings.W > 720 ||
				!tt.HasText(locales.MihomoGone()) || !tt.HasText(locales.MihomoDelayTimeout()) {
				t.Fatal("minimum window lost its settings, removed status or timeout")
			}
			saveShot(t, tt, "mihomo-minimum-"+lang+".png")
		})
	}
}
