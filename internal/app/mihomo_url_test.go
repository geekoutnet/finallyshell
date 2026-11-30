package app

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"finallyshell/internal/subscription"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// TestMihomoSubscriptionURLEditable shows a subscription's URL as text in
// its settings, saves a new one to the credential store, and fetches it.
func TestMihomoSubscriptionURLEditable(t *testing.T) {
	fakeMihomoValidation(t)
	var mu sync.Mutex
	var fetched []string
	replaceMihomoTestFunc(t, &subscriptionFetch, func(_ context.Context, _ *http.Client, address string) (*subscription.Result, error) {
		mu.Lock()
		fetched = append(fetched, address)
		mu.Unlock()
		return &subscription.Result{Entries: []*subscription.Entry{mihomoTestEntry("Tokyo 01", "tokyo.example.org")}}, nil
	})
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	src := a.mihomo.store.Sources[0]
	old, next := "https://subscriptions.example.org/old-token", "https://subscriptions.example.org/new-token"
	if p.SecretSet(mihomoSourceSecret(src.ID), old) != nil {
		t.Fatal("could not prepare the credential")
	}
	a.mihomo.mgr.source = src.ID
	mihomoClick(t, tt, locales.MihomoSourceSettings())
	tt.Frame()
	field, ok := tt.AccessByRole(ui.RoleTextField, locales.MihomoURL())
	if !ok || field.Value != old {
		t.Fatalf("the URL is not shown as text: %+v %v", field, ok)
	}
	saveShot(t, tt, "mihomo-source-settings-en.png")
	a.mihomo.mgr.importing.address = next
	mihomoClick(t, tt, locales.Save())
	if got, _, _ := p.SecretGet(mihomoSourceSecret(src.ID)); got != next {
		t.Fatalf("stored URL %q", got)
	}
	p.until(t, "the new URL fetched", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(fetched) > 0 && fetched[len(fetched)-1] == next
	})
}

// TestMihomoSubscriptionURLInvalid refuses a URL that is not HTTP(S).
func TestMihomoSubscriptionURLInvalid(t *testing.T) {
	fakeMihomoValidation(t)
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	src := a.mihomo.store.Sources[0]
	old := "https://subscriptions.example.org/old-token"
	p.SecretSet(mihomoSourceSecret(src.ID), old)
	a.mihomo.mgr.source = src.ID
	mihomoClick(t, tt, locales.MihomoSourceSettings())
	a.mihomo.mgr.importing.address = "not a url"
	mihomoClick(t, tt, locales.Save())
	if a.mihomo.mgr.importing == nil || a.mihomo.mgr.importing.problem != locales.MihomoURLInvalid() {
		t.Fatal("an invalid URL was saved")
	}
	if got, _, _ := p.SecretGet(mihomoSourceSecret(src.ID)); got != old {
		t.Fatalf("stored URL changed to %q", got)
	}
}
