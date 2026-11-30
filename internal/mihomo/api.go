package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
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

	diagnostics diagnosticMask
}

// ErrDelayTimeout is the controller's response when a delay test timed out.
var ErrDelayTimeout = errors.New("mihomo delay test timed out")

// Version is GET /version's version.
func (a *API) Version(ctx context.Context) (string, error) {
	return a.version(ctx, true)
}

func (a *API) version(ctx context.Context, authenticate bool) (string, error) {
	var response struct {
		Version string `json:"version"`
	}
	if err := a.request(ctx, http.MethodGet, "/version", nil, &response, authenticate); err != nil {
		return "", fmt.Errorf("mihomo version: %w", err)
	}
	if response.Version == "" {
		return "", errors.New("missing version in mihomo response")
	}
	return response.Version, nil
}

// Reload makes the kernel read the configuration file at path again:
// PUT /configs?force=true with {"path": path, "payload": ""}.
func (a *API) Reload(ctx context.Context, path string) error {
	secrets, usable := configDiagnosticSecrets(path)
	a.diagnostics.add(secrets, !usable)
	body, err := json.Marshal(map[string]string{"path": path, "payload": ""})
	if err != nil {
		return err
	}
	if err := a.request(ctx, http.MethodPut, "/configs?force=true", bytes.NewReader(body), nil, true); err != nil {
		return fmt.Errorf("reload mihomo: %w", err)
	}
	return nil
}

// Delay tests the proxy named name: GET /proxies/{name}/delay with url
// and timeout (milliseconds), the time the request took.
func (a *API) Delay(ctx context.Context, name, testURL string, timeout time.Duration) (time.Duration, error) {
	query := url.Values{"url": {testURL}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}.Encode()
	var response struct {
		Delay *int64 `json:"delay"`
	}
	err := a.request(ctx, http.MethodGet, "/proxies/"+escapeProxyName(name)+"/delay?"+query, nil, &response, true, testTargetSecrets(testURL)...)
	if err != nil {
		var status *controllerStatusError
		if errors.As(err, &status) && (status.code == http.StatusRequestTimeout || status.code == http.StatusGatewayTimeout) {
			return 0, ErrDelayTimeout
		}
		return 0, fmt.Errorf("mihomo delay: %w", err)
	}
	if response.Delay == nil || *response.Delay < 0 || *response.Delay > int64(time.Duration(1<<63-1)/time.Millisecond) {
		return 0, errors.New("invalid delay in mihomo response")
	}
	return time.Duration(*response.Delay) * time.Millisecond, nil
}

func testTargetSecrets(target string) []string {
	secrets := []string{target}
	if parsed, err := url.Parse(target); err == nil {
		for _, values := range parsed.Query() {
			secrets = append(secrets, values...)
		}
		if parsed.User != nil {
			value, _ := parsed.User.Password()
			secrets = append(secrets, parsed.User.Username(), value)
		}
	}
	return secrets
}

func escapeProxyName(name string) string {
	// A proxy named "." or ".." still occupies one path segment.
	switch name {
	case ".":
		return "%2E"
	case "..":
		return "%2E%2E"
	default:
		return url.PathEscape(name)
	}
}

var directControllerTransport = &http.Transport{Proxy: nil, IdleConnTimeout: 30 * time.Second}

func (a *API) validateAddress() error {
	if a == nil {
		return errors.New("missing mihomo controller")
	}
	host, port, err := net.SplitHostPort(a.Addr)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host != "127.0.0.1" || portErr != nil || portNumber == 0 {
		return errors.New("mihomo controller must use a port on 127.0.0.1")
	}
	return nil
}

func (a *API) requiresAuth(ctx context.Context) bool {
	_, err := a.version(ctx, false)
	var status *controllerStatusError
	return errors.As(err, &status) && status.code == http.StatusUnauthorized
}

func (a *API) request(ctx context.Context, method, route string, body io.Reader, result any, authenticate bool, extra ...string) error {
	if err := a.validateAddress(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+a.Addr+route, body)
	if err != nil {
		return errors.New("invalid mihomo controller request")
	}
	if authenticate {
		req.Header.Set("Authorization", "Bearer "+a.Secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Timeout: 35 * time.Second}
	if a.Client != nil {
		client = *a.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Transport == nil {
		client.Transport = directControllerTransport
	} else if transport, ok := client.Transport.(*http.Transport); ok && transport.Proxy != nil {
		direct := transport.Clone()
		direct.Proxy = nil
		client.Transport = direct
		defer direct.CloseIdleConnections()
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return fmt.Errorf("controller request: %w", context.DeadlineExceeded)
		}
		return errors.New(shortDiagnostic(a.diagnostics.clean(err.Error(), false, append(extra, a.Secret)...)))
	}
	defer res.Body.Close()
	wantStatus := http.StatusOK
	if result == nil {
		wantStatus = http.StatusNoContent
	}
	decoder := json.NewDecoder(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode != wantStatus {
		var failure struct {
			Message string `json:"message"`
		}
		status := &controllerStatusError{code: res.StatusCode}
		if decoder.Decode(&failure) == nil {
			status.message = shortDiagnostic(a.diagnostics.clean(failure.Message, false, append(extra, a.Secret)...))
		}
		return status
	}
	if result != nil && decoder.Decode(result) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("invalid JSON in mihomo response")
	}
	return nil
}

type controllerStatusError struct {
	code    int
	message string
}

func (e *controllerStatusError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.code, e.message)
	}
	return fmt.Sprintf("HTTP %d", e.code)
}
