package app

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
	"finallyshell/locales"
)

// TestMihomoPreviewDelayTests tests the nodes of an import preview before
// importing them, and picks the reachable ones for the user to adjust.
func TestMihomoPreviewDelayTests(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			fakeMihomoValidation(t)
			fakeMihomoImport(t, func([]int) {})
			replaceMihomoTestFunc(t, &subscriptionFetch, func(context.Context, *http.Client, string) (*subscription.Result, error) {
				return &subscription.Result{Entries: []*subscription.Entry{
					mihomoTestEntry("Tokyo 01", "tokyo.example.org"),
					mihomoTestEntry("Osaka", "osaka.example.org"),
					mihomoTestEntry("Taipei", "taipei.example.org"),
					{Name: "Singapore beta", Problem: "unsupported transport"},
				}}, nil
			})
			replaceMihomoTestFunc(t, &mihomoRuntimeDelay, func(_ *mihomo.Runtime, _ context.Context, id string) (time.Duration, error) {
				if id == mihomoPreviewNodeID(1) {
					return 0, context.DeadlineExceeded
				}
				return 62 * time.Millisecond, nil
			})
			a, p, tt := openMihomoTestWindow(t)
			p.SetLocale(lang)
			tt.SetSize(1040, 640)
			mihomoClick(t, tt, locales.MihomoAddSubscription())
			form := a.mihomo.mgr.importing
			form.name, form.address = "East Asia", "https://subscriptions.example.org/preview-delays"
			mihomoClick(t, tt, locales.MihomoPreview())
			p.until(t, "verified preview", func() bool { return form.verified })
			mihomoClick(t, tt, locales.MihomoTestPreview())
			p.until(t, "preview tests", func() bool { return form.tests != nil && !form.mihomoPreviewTesting() })
			for i := range 3 {
				if form.tests.results[i] == nil {
					t.Fatalf("entry %d was not tested", i)
				}
			}
			if form.tests.results[3] != nil {
				t.Fatal("an entry that cannot be imported was tested")
			}
			tt.Frame()
			if !tt.HasText("62 ms") || !tt.HasText(locales.MihomoDelayTimeout()) {
				t.Fatalf("the preview does not show the results: %q", tt.Texts())
			}
			mihomoClick(t, tt, locales.MihomoSelectReachable())
			if !slices.Equal(form.checked, []bool{true, false, true, false}) {
				t.Fatalf("picked %v, want the reachable ones", form.checked)
			}
			tt.Frame()
			saveShot(t, tt, "mihomo-preview-delays-"+lang+".png")
			mihomoClick(t, tt, locales.Cancel())
			if a.mihomo.mgr.importing != nil || form.tests != nil {
				t.Fatal("closing the preview left its tests")
			}
		})
	}
}
