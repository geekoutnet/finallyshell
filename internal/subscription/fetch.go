package subscription

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
)

const maxDownloadBytes = 16 * 1024 * 1024

// Fetch downloads and parses a subscription using the caller's HTTP client.
// It limits the response to 16 MiB and omits URLs from download errors.
func Fetch(ctx context.Context, c *http.Client, url string) (*Result, error) {
	if c == nil {
		return nil, errors.New("download subscription: missing HTTP client")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil || !isHTTPURL(req.URL) {
		return nil, errors.New("download subscription: invalid URL")
	}
	req.Header.Set("User-Agent", "clash.meta")
	client := *c
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// The default Referer contains the previous URL, including its token.
		req.Header.Del("Referer")
		if c.CheckRedirect != nil {
			return c.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, downloadError(err, "network error")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download subscription: HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes+1))
	if len(body) > maxDownloadBytes {
		return nil, errors.New("download subscription: response exceeds 16 MiB")
	}
	if err != nil {
		return nil, downloadError(err, "read response body")
	}
	result, err := Parse(body)
	if err != nil {
		return nil, fmt.Errorf("download subscription: parse response: %w", err)
	}
	result.Usage = parseUsage(resp.Header.Get("subscription-userinfo"))
	if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("profile-update-interval"))); err == nil && n > 0 {
		result.Interval = n
	}
	return result, nil
}

func downloadError(err error, message string) error {
	// HTTP and transport errors may include URLs or data from the remote peer.
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("download subscription: %w", context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("download subscription: %w", context.DeadlineExceeded)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		message = "network timeout"
	}
	return errors.New("download subscription: " + message)
}

func parseUsage(raw string) *config.MihomoUsage {
	var value config.MihomoUsage
	var found bool
	for part := range strings.SplitSeq(raw, ";") {
		key, text, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "upload":
			value.Upload = n
		case "download":
			value.Download = n
		case "total":
			value.Total = n
		case "expire":
			if n > 0 {
				expiry := time.Unix(n, 0).UTC()
				if expiry.Year() < 1970 || expiry.Year() > 9999 {
					continue // The stored time must be representable as RFC 3339.
				}
				value.Expire = expiry
			}
		default:
			continue
		}
		found = true
	}
	if !found {
		return nil
	}
	return &value
}

// FetchProviders appends the nodes from the caller-approved provider URLs.
func FetchProviders(ctx context.Context, c *http.Client, r *Result, urls []string) error {
	var entries []*Entry
	for _, url := range urls {
		provider, err := Fetch(ctx, c, url)
		if err != nil {
			return err
		}
		if provider.Format != FormatClash && provider.Format != FormatLinks {
			return errors.New("download subscription: unsupported provider format")
		}
		entries = append(entries, provider.Entries...)
	}
	r.Entries = append(r.Entries, entries...)
	return nil
}
