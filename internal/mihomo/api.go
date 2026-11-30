package mihomo

import (
	"context"
	"net/http"
	"time"
)

// The kernel's HTTP API (external-controller), on 127.0.0.1 with the
// secret of this run as "Authorization: Bearer <secret>". Only what the
// app needs: see https://wiki.metacubex.one/api/.

// API is a client of a running kernel's API.
type API struct {
	// Addr is the controller's host:port.
	Addr   string
	Secret string
	// Client is the HTTP client, which must not use a proxy: nil for one
	// of its own.
	Client *http.Client
}

// Version is GET /version's version.
func (a *API) Version(ctx context.Context) (string, error) {
	return "", ErrNotImplemented
}

// Reload makes the kernel read the configuration file at path again:
// PUT /configs?force=true with {"path": path}.
func (a *API) Reload(ctx context.Context, path string) error {
	return ErrNotImplemented
}

// Delay tests the proxy named name: GET /proxies/{name}/delay with url
// and timeout (milliseconds), the time the request took.
func (a *API) Delay(ctx context.Context, name, url string, timeout time.Duration) (time.Duration, error) {
	return 0, ErrNotImplemented
}
