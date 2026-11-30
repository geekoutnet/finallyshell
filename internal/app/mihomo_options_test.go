package app

import (
	"testing"

	"finallyshell/locales"
)

// TestMihomoOptionsPage manages the subscriptions and nodes on Options'
// Mihomo page: the same library as the Mihomo window, whose forms show on
// the page without opening the window. A chosen source's details are
// drawn on the accent (see the screenshots).
func TestMihomoOptionsPage(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p := testApp(t)
			t.Cleanup(a.closeMihomo)
			p.SetLocale(lang)
			a.mihomo.store = mihomoTestStore()
			src := a.mihomo.store.Sources[0]
			a.mihomo.mgr.source = src.ID
			a.optionsNav.Page = pageMihomo
			a.openOptions()
			tt := p.show(t, WindowOptions)
			p.tt = tt
			tt.SetSize(1100, 760)
			tt.Frame()
			if !tt.HasText(locales.MihomoTitle()) || !tt.HasText(src.Name) || !tt.HasText("Tokyo 01") {
				t.Fatalf("no library on the page: %q", tt.Texts())
			}
			saveShot(t, tt, "options-mihomo-"+lang+".png")

			mihomoClick(t, tt, locales.MihomoAddSubscription())
			tt.Frame()
			if a.mihomo.mgr.importing == nil || a.mihomo.mgr.owner != WindowOptions || a.windowOpen(windowMihomo) {
				t.Fatalf("the form: owner %q, window open %v", a.mihomo.mgr.owner, a.windowOpen(windowMihomo))
			}
			if !tt.HasText(locales.MihomoPreview()) {
				t.Fatalf("the form is not on the page: %q", tt.Texts())
			}
			mihomoClick(t, tt, locales.Cancel())
			if a.mihomo.mgr.importing != nil {
				t.Fatal("cancel left the form open")
			}
		})
	}
}

// TestMihomoDialogsShowInTheirWindow keeps a form opened in the Mihomo
// window out of Options' page while both are open.
func TestMihomoDialogsShowInTheirWindow(t *testing.T) {
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	mihomoClick(t, tt, locales.MihomoAddSubscription())
	if a.mihomo.mgr.owner != windowMihomo {
		t.Fatalf("owner %q", a.mihomo.mgr.owner)
	}
	a.optionsNav.Page = pageMihomo
	a.openOptions()
	opts := p.show(t, WindowOptions)
	opts.SetSize(1100, 760)
	opts.Frame()
	if opts.HasText(locales.MihomoPreview()) {
		t.Fatal("the window's form also shows on Options' page")
	}
	tt.Frame()
	if !tt.HasText(locales.MihomoPreview()) {
		t.Fatal("the form left the Mihomo window")
	}
}
