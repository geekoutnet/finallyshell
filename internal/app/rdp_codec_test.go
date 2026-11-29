package app

import (
	"context"
	"errors"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/rdpnative"
	"finallyshell/locales"
)

func TestRDPCodecOptIn(t *testing.T) {
	a, p := testApp(t)
	useRDPLibrary(t, nil)
	oldNeeds, oldFetch := rdpNeedsOpenH264, rdpFetchOpenH264
	t.Cleanup(func() { rdpNeedsOpenH264, rdpFetchOpenH264 = oldNeeds, oldFetch })
	rdpNeedsOpenH264 = func() bool { return true }
	downloads := make(chan struct{}, 2)
	results := make(chan error, 2)
	rdpFetchOpenH264 = func(ctx context.Context) (string, error) {
		downloads <- struct{}{}
		select {
		case err := <-results:
			return "/cached/openh264", err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	a.optionsNav.Page = pageNetwork
	a.openOptions()
	tt := p.show(t, WindowOptions)
	if !tt.HasText(rdpnative.OpenH264Attribution) {
		t.Fatal("Cisco OpenH264 attribution is missing")
	}
	if len(downloads) != 0 || a.settings.RDPUseOpenH264 {
		t.Fatal("OpenH264 enabled or downloaded without consent")
	}
	saveShot(t, tt, "rdp-openh264-options-en.png")
	a.setLanguage("zh-Hans")
	tt.Frame()
	saveShot(t, tt, "rdp-openh264-options-zh.png")
	click := func() {
		t.Helper()
		tt.Frame()
		if err := tt.Click(locales.RdpOpenH264Enable()); err != nil {
			t.Fatal(err)
		}
	}
	click()
	results <- errors.New("offline")
	p.until(t, "download error", func() bool { tt.Frame(); return tt.HasText(locales.RdpOpenH264Failed()) })
	if a.settings.RDPUseOpenH264 {
		t.Fatal("OpenH264 enabled after a failed download")
	}
	click()
	results <- nil
	p.until(t, "OpenH264 enabled", func() bool { return a.settings.RDPUseOpenH264 })
	if !config.LoadSettings().RDPUseOpenH264 || len(downloads) != 2 {
		t.Fatal("OpenH264 preference was not saved after the explicit retry")
	}
	click()
	if config.LoadSettings().RDPUseOpenH264 || len(downloads) != 2 {
		t.Fatal("disabling OpenH264 did not save off or triggered a download")
	}
}
