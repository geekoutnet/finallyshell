package dockerhub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestDockerHubCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v2/search/repositories/":
			if q.Get("query") != "web & cache" || q.Get("page") != "2" || q.Get("page_size") != "25" {
				t.Error("incorrect search query", q)
			}
			fmt.Fprint(w, `{"next":"https://untrusted.invalid/","results":[{"repo_name":"library/nginx","short_description":"Web server","star_count":24,"pull_count":777,"is_official":true}]}`)
		case "/v2/repositories/library/":
			if q.Get("page_size") != "100" {
				t.Error("incorrect library query", q)
			}
			if q.Get("page") == "1" {
				fmt.Fprint(w, `{"next":"https://untrusted.invalid/","results":[{"name":"nim","pull_count":20}]}`)
			} else if q.Get("page") == "2" {
				fmt.Fprint(w, `{"results":[{"name":"nginx","description":"HTTP server","pull_count":100,"last_updated":"2026-11-30T12:00:00Z"}]}`)
			} else {
				t.Error("unexpected library page", q)
			}
		case "/v2/repositories/library/nginx/tags":
			if q.Get("name") != "alpine" || q.Get("page_size") != "50" || q.Get("page") != "1" {
				t.Error("incorrect tags query", q)
			}
			fmt.Fprint(w, `{"results":[{"name":"alpine","digest":"sha256:abcdef","full_size":1234,"last_updated":"2026-11-30T12:00:00Z","images":[{"os":"linux","architecture":"arm","variant":"v7"},{"os":"linux","architecture":"amd64"},{"os":"linux","architecture":"amd64"},{"os":"unknown","architecture":"unknown"}]}]}`)
		default:
			t.Error("unexpected endpoint", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{server.URL, server.Client()}
	results, next, err := client.Search(t.Context(), "web & cache", 2)
	if err != nil || !next || len(results) != 1 || results[0].URL() != hubURL+"/_/nginx" || results[0].Stars != 24 || results[0].Pulls != 777 || results[0].Description != "Web server" {
		t.Fatalf("search %v, %v, %v", results, next, err)
	}
	library, err := client.Library(t.Context())
	if err != nil || len(library) != 2 || library[0].Name != "nginx" || !library[0].Official || library[0].Updated.IsZero() {
		t.Fatalf("library %v, %v", library, err)
	}
	tags, next, err := client.Tags(t.Context(), library[0], "alpine", 1)
	if err != nil || next || len(tags) != 1 || tags[0].Size != 1234 || tags[0].Digest != "sha256:abcdef" || !slices.Equal(tags[0].Platforms(), []string{"linux/amd64", "linux/arm/v7"}) {
		t.Fatalf("tags %v, %v, %v", tags, next, err)
	}
	if u := SearchURL("a&b"); !strings.Contains(u, "q=a%26b") {
		t.Fatal(u)
	}
	if u := (Repository{Name: "demo/team"}).URL(); u != hubURL+"/r/demo/team" {
		t.Fatal(u)
	}
}

func TestDockerHubErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("query") {
		case "limit":
			w.WriteHeader(http.StatusTooManyRequests)
		case "large":
			fmt.Fprint(w, strings.Repeat("a", (4<<20)+1))
		default:
			fmt.Fprint(w, `{broken`)
		}
	}))
	defer server.Close()
	client := &Client{server.URL, server.Client()}
	for _, query := range []string{"limit", "large", "malformed"} {
		if _, _, err := client.Search(t.Context(), query, 1); err == nil {
			t.Errorf("accepted invalid response to %q", query)
		}
	}
}
