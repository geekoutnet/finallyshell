package subscription

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const downloadMarker = "do-not-print"

func TestFetchHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.UserAgent() != "clash.meta" {
			t.Error("wrong method or User-Agent")
		}
		w.Header().Set("Subscription-Userinfo", "upload=12; download = 34; total=3600; expire=2000000000; other=invalid")
		w.Header().Set("Profile-Update-Interval", " 6 ")
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, "trojan://demo@edge.invalid:443#node")
	}))
	t.Cleanup(server.Close)
	result, err := Fetch(t.Context(), server.Client(), server.URL+"/feed?credential="+downloadMarker)
	if err != nil || result == nil || result.Format != FormatLinks || len(result.Entries) != 1 {
		t.Fatal("downloading or parsing the subscription failed")
	}
	usage := result.Usage
	if usage == nil || usage.Upload != 12 || usage.Download != 34 || usage.Total != 3600 || !usage.Expire.Equal(time.Unix(2000000000, 0)) || result.Interval != 6 {
		t.Fatal("incorrect subscription headers")
	}
}

func TestFetchSizeLimit(t *testing.T) {
	const maxBytes = 16 * 1024 * 1024
	for _, tc := range []struct {
		label string
		extra int
	}{
		{"at limit", 0}, {"over limit", 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				prefix := "trojan://demo@edge.invalid:443#node"
				io.WriteString(w, prefix)
				io.WriteString(w, strings.Repeat(" ", maxBytes+tc.extra-len(prefix)))
			}))
			t.Cleanup(server.Close)
			result, err := Fetch(t.Context(), server.Client(), server.URL+"/"+downloadMarker)
			if tc.extra == 0 {
				if err != nil || result == nil || len(result.Entries) != 1 || result.Usage != nil || result.Interval != 0 {
					t.Fatal("body at the limit or absent headers were handled incorrectly")
				}
				return
			}
			assertDownloadError(t, result, err, "16 MiB")
		})
	}
}

func TestFetchIgnoresInvalidHeaderValues(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=-1;download=23;total=invalid;expire=9223372036854775807")
		w.Header().Set("Profile-Update-Interval", "-2")
		io.WriteString(w, "trojan://demo@edge.invalid:443#node")
	}))
	t.Cleanup(server.Close)
	result, err := Fetch(t.Context(), server.Client(), server.URL)
	if err != nil || result == nil || result.Usage == nil || result.Usage.Download != 23 || result.Usage.Upload != 0 || result.Usage.Total != 0 || !result.Usage.Expire.IsZero() || result.Interval != 0 {
		t.Fatal("malformed headers affected valid metadata or gave an expiry that cannot be stored")
	}
}

func TestFetchRedactsErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad":
			w.WriteHeader(http.StatusForbidden)
		case "/invalid":
			io.WriteString(w, "{invalid "+downloadMarker+"}")
		case "/error-reading":
			w.Header().Set("Content-Length", strconv.Itoa(1000))
			io.WriteString(w, "partial response "+downloadMarker)
		default:
			t.Error("unexpected request")
		}
	}))
	t.Cleanup(server.Close)
	for _, tc := range []struct{ path, problem string }{
		{"/bad", "403"}, {"/invalid", "parse"}, {"/error-reading", "read"},
	} {
		result, err := Fetch(t.Context(), server.Client(), server.URL+tc.path+"?credential="+downloadMarker)
		assertDownloadError(t, result, err, tc.problem)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := Fetch(ctx, server.Client(), server.URL+"/"+downloadMarker)
	assertDownloadError(t, result, err, "canceled")
	result, err = Fetch(t.Context(), server.Client(), "http://%xx/"+downloadMarker)
	assertDownloadError(t, result, err, "invalid URL")
	server.Close()
	result, err = Fetch(t.Context(), server.Client(), server.URL+"/"+downloadMarker)
	assertDownloadError(t, result, err, "network")
}

func TestFetchRedirectOmitsSubscriptionReferer(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "" {
			t.Error("redirect forwarded the subscription URL as Referer")
		}
		io.WriteString(w, "trojan://demo@edge.invalid:443#node")
	}))
	t.Cleanup(destination.Close)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	t.Cleanup(source.Close)
	requests := 0
	client := source.Client()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		requests++
		return nil
	}
	result, err := Fetch(t.Context(), client, source.URL+"/"+downloadMarker)
	if err != nil || result == nil || len(result.Entries) != 1 || requests != 1 {
		t.Fatal("redirect was not followed with the provided client's policy")
	}
}

func TestFetchProviders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/clash":
			io.WriteString(w, "proxies: [{name: YAML, type: trojan, server: edge.invalid, port: 443, password: demo}]\nproxy-providers: {nested: {type: http, url: 'http://"+r.Host+"/nested'}}")
		case "/links":
			io.WriteString(w, "trojan://demo@alt.invalid:443#Links")
		case "/error":
			w.WriteHeader(http.StatusBadGateway)
		default:
			t.Error("requested a provider the caller did not choose")
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	result := mustParse(t, "trojan://demo@edge.invalid:443#Original", FormatLinks, 1)
	result.Providers = []string{server.URL + "/not-chosen"}
	if err := FetchProviders(t.Context(), server.Client(), result, []string{server.URL + "/clash", server.URL + "/links"}); err != nil {
		t.Fatal("provider download failed")
	}
	if len(result.Entries) != 3 || result.Entries[0].Name != "Original" || result.Entries[1].Name != "YAML" || result.Entries[2].Name != "Links" || len(result.Providers) != 1 {
		t.Fatal("provider nodes were not appended in the requested order")
	}
	if err := FetchProviders(t.Context(), server.Client(), result, []string{server.URL + "/clash", server.URL + "/error?credential=" + downloadMarker}); err == nil || strings.Contains(err.Error(), downloadMarker) || len(result.Entries) != 3 {
		t.Fatal("provider failures leaked details or left partial nodes")
	}
}

func assertDownloadError(t *testing.T, result *Result, err error, want string) {
	t.Helper()
	if result != nil || err == nil {
		t.Fatal("failed download returned a result or no error")
	}
	if msg := err.Error(); !strings.HasPrefix(msg, "download subscription: ") || !strings.Contains(msg, want) || strings.Contains(msg, downloadMarker) || strings.Contains(msg, "://") {
		t.Errorf("download error must be redacted and identify %q", want)
	}
}
