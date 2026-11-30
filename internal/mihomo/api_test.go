package mihomo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIControllerRequests(t *testing.T) {
	secret := rand.Text()
	name := "a/b ?东京#%"
	testURL := "https://example.test/a?key=one&other=two"
	configPath := `C:\test dir\config.yaml`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("missing controller authorization")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.EscapedPath() {
		case "/version":
			if r.Method != http.MethodGet {
				t.Error("version did not use GET")
			}
			_, _ = w.Write([]byte(`{"version":"v1.19.34","meta":true}`))
		case "/configs":
			var body map[string]string
			err := json.NewDecoder(r.Body).Decode(&body)
			if r.Method != http.MethodPut || r.URL.Query().Get("force") != "true" || r.Header.Get("Content-Type") != "application/json" ||
				err != nil || len(body) != 2 || body["path"] != configPath || body["payload"] != "" {
				t.Error("invalid reload request")
			}
			w.WriteHeader(http.StatusNoContent)
		case "/proxies/a%2Fb%20%3F%E4%B8%9C%E4%BA%AC%23%25/delay":
			if r.Method != http.MethodGet || r.URL.Query().Get("url") != testURL || r.URL.Query().Get("timeout") != "1250" {
				t.Error("invalid delay request")
			}
			_, _ = w.Write([]byte(`{"delay":17}`))
		default:
			t.Error("unexpected controller path")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	api := &API{Addr: server.Listener.Addr().String(), Secret: secret}
	ctx := context.Background()
	if got, err := api.Version(ctx); err != nil || got != "v1.19.34" {
		t.Fatal("controller did not return the version")
	}
	if err := api.Reload(ctx, configPath); err != nil {
		t.Fatal("controller did not accept the reload")
	}
	if got, err := api.Delay(ctx, name, testURL, 1250*time.Millisecond); err != nil || got != 17*time.Millisecond {
		t.Fatal("controller did not return the delay in milliseconds")
	}
}

func TestAPIControllerErrors(t *testing.T) {
	secret := rand.Text()
	testToken := rand.Text()
	testURL := "https://example.test/?key=" + testToken
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		isTimeout bool
		want      string
	}{
		{"request timeout", http.StatusRequestTimeout, "", true, ""},
		{"gateway timeout", http.StatusGatewayTimeout, "", true, ""},
		{"json message", http.StatusBadRequest, `{"message":"invalid proxy ` + secret + " " + testURL + " " + testToken + `"}`, false, "invalid proxy"},
		{"non-json body", http.StatusBadGateway, secret, false, "502"},
		{"missing delay", http.StatusOK, `{"message":"unavailable"}`, false, "delay"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)
			api := &API{Addr: server.Listener.Addr().String(), Secret: secret, Client: server.Client()}
			_, err := api.Delay(context.Background(), "node", testURL, time.Second)
			if tc.isTimeout {
				if !errors.Is(err, ErrDelayTimeout) {
					t.Fatal("delay request did not report a timeout")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal("delay error did not contain the expected diagnostic")
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), testToken) {
				t.Fatal("delay error exposed sensitive data")
			}
		})
	}
}

func TestAPIControllerSkipsProxyAndRedirects(t *testing.T) {
	var forwarded atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarded.Add(1)
		_, _ = w.Write([]byte(`{"version":"wrong"}`))
	}))
	t.Cleanup(other.Close)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	t.Cleanup(controller.Close)
	proxyURL, err := url.Parse(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	api := &API{Addr: controller.Listener.Addr().String(), Secret: rand.Text(), Client: &http.Client{Transport: transport}}
	if _, err := api.Version(context.Background()); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatal("controller did not report its redirect as an error")
	}
	if forwarded.Load() != 0 {
		t.Fatal("controller request went to another listener")
	}
}

func TestAPIReloadMasksNewConfiguration(t *testing.T) {
	transportKey := rand.Text()
	listenerKey := "428493107002"
	file := filepath.Join(t.TempDir(), "config.yaml")
	// Check also accepts YAML supplied by its caller. Numeric scalar values
	// can be read as text by the kernel's auth configuration.
	writeKernelTestFile(t, file, []byte("proxies:\n  - uuid: "+transportKey+"\nlisteners:\n  - users:\n      - password: "+listenerKey+"\n"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "invalid node " + transportKey + " " + listenerKey})
	}))
	t.Cleanup(server.Close)
	api := &API{Addr: server.Listener.Addr().String(), Secret: rand.Text()}
	err := api.Reload(context.Background(), file)
	if err == nil || !strings.Contains(err.Error(), "invalid node") {
		t.Fatal("reload did not return the controller diagnostic")
	}
	if strings.Contains(err.Error(), transportKey) || strings.Contains(err.Error(), listenerKey) {
		t.Fatal("reload error exposed sensitive configuration data")
	}
}

func TestAPIReadinessRequiresAuthenticatedController(t *testing.T) {
	secret := rand.Text()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"v1.19.34","meta":true}`))
	}))
	t.Cleanup(server.Close)
	api := &API{Addr: server.Listener.Addr().String(), Secret: secret}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ready := make(chan struct{})
	go pollKernel(ctx, api, ready)
	select {
	case <-ready:
		t.Fatal("readiness accepted a controller that ignores authentication")
	case <-ctx.Done():
	}
}
