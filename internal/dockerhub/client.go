// Package dockerhub reads Docker Hub's public repository and tag metadata.
package dockerhub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/netproxy"
)

const hubURL = "https://hub.docker.com"

type Client struct {
	base string
	http *http.Client
}

func New() *Client {
	return &Client{hubURL, &http.Client{
		Transport: netproxy.Transport(), Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type Repository struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Stars       int64     `json:"star_count"`
	Pulls       int64     `json:"pull_count"`
	Official    bool      `json:"is_official"`
	Updated     time.Time `json:"last_updated"`
}

// Path returns the qualified Hub repository path, including library for
// official repositories.
func (r Repository) Path() string {
	if !strings.Contains(r.Name, "/") {
		return "library/" + r.Name
	}
	return r.Name
}

func (r Repository) URL() string {
	namespace, name, _ := strings.Cut(r.Path(), "/")
	if r.Official && namespace == "library" {
		return hubURL + "/_/" + url.PathEscape(name)
	}
	return hubURL + "/r/" + url.PathEscape(namespace) + "/" + url.PathEscape(name)
}

func SearchURL(term string) string {
	return hubURL + "/search?" + url.Values{"q": {term}, "type": {"image"}}.Encode()
}

type Tag struct {
	Name    string     `json:"name"`
	Digest  string     `json:"digest"`
	Updated time.Time  `json:"last_updated"`
	Size    int64      `json:"full_size"`
	Images  []Platform `json:"images"`
}

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

func (t Tag) Platforms() []string {
	var platforms []string
	for _, p := range t.Images {
		if p.OS == "" || p.Architecture == "" || p.OS == "unknown" || p.Architecture == "unknown" {
			continue
		}
		name := p.OS + "/" + p.Architecture
		if p.Variant != "" {
			name += "/" + p.Variant
		}
		platforms = append(platforms, name)
	}
	slices.Sort(platforms)
	return slices.Compact(platforms)
}

type page[T any] struct {
	Results []T    `json:"results"`
	Next    string `json:"next"`
}

func (c *Client) Search(ctx context.Context, term string, number int) ([]Repository, bool, error) {
	type hit struct {
		Repository
		RepoName string `json:"repo_name"`
		Summary  string `json:"short_description"`
	}
	var data page[hit]
	err := c.get(ctx, "/v2/search/repositories/", pagination(number, "25", "query", term), &data)
	var rows []Repository
	for _, item := range data.Results {
		row := item.Repository
		row.Name, row.Description = item.RepoName, item.Summary
		rows = append(rows, row)
	}
	return rows, data.Next != "", err
}

func (c *Client) Library(ctx context.Context) ([]Repository, error) {
	var rows []Repository
	for number := 1; ; number++ {
		var data page[Repository]
		if err := c.get(ctx, "/v2/repositories/library/", pagination(number, "100", "", ""), &data); err != nil {
			return nil, err
		}
		for _, row := range data.Results {
			row.Official = true
			rows = append(rows, row)
		}
		if data.Next == "" {
			break
		}
		if number == 20 {
			return nil, errors.New("too many Docker Hub library pages")
		}
	}
	slices.SortStableFunc(rows, func(a, b Repository) int {
		return cmp.Or(cmp.Compare(b.Pulls, a.Pulls), cmp.Compare(a.Name, b.Name))
	})
	return rows, nil
}

func (c *Client) Tags(ctx context.Context, repo Repository, filter string, number int) ([]Tag, bool, error) {
	ns, name, _ := strings.Cut(repo.Path(), "/")
	var data page[Tag]
	err := c.get(ctx, "/v2/repositories/"+url.PathEscape(ns)+"/"+url.PathEscape(name)+"/tags", pagination(number, "50", "name", filter), &data)
	return data.Results, data.Next != "", err
}

func pagination(number int, size, key, value string) url.Values {
	query := url.Values{"page": {strconv.Itoa(max(number, 1))}, "page_size": {size}}
	if key != "" && value != "" {
		query.Set(key, value)
	}
	return query
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Docker Hub: HTTP %d", res.StatusCode)
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("Docker Hub response too large")
	}
	return json.Unmarshal(raw, out)
}
