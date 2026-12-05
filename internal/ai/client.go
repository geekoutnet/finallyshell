package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/netproxy"
)

// The protocols a client speaks to its endpoint.
const (
	ProtocolOpenAI    = ""          // OpenAI chat completions (the default)
	ProtocolResponses = "responses" // OpenAI Responses API
	ProtocolAnthropic = "anthropic" // Anthropic Messages API
)

type Preset struct{ ID, Label, Endpoint, Protocol string }

func Presets() []Preset {
	return []Preset{
		{"openai", "OpenAI", "https://api.openai.com/v1", ProtocolOpenAI},
		{"deepseek", "DeepSeek", "https://api.deepseek.com/v1", ProtocolOpenAI},
		{"qwen", "Qwen / DashScope", "https://dashscope.aliyuncs.com/compatible-mode/v1", ProtocolOpenAI},
		{"moonshot", "Moonshot / Kimi", "https://api.moonshot.cn/v1", ProtocolOpenAI},
		{"zhipu", "Zhipu GLM", "https://open.bigmodel.cn/api/paas/v4", ProtocolOpenAI},
		{"ollama", "Ollama", "http://localhost:11434/v1", ProtocolOpenAI},
		{"openrouter", "OpenRouter", "https://openrouter.ai/api/v1", ProtocolOpenAI},
		{"magpie", "Magpie API", "http://127.0.0.1:3425/v1", ProtocolOpenAI},
		{"anthropic", "Anthropic Claude", "https://api.anthropic.com/v1", ProtocolAnthropic},
		{"custom", "", "", ProtocolOpenAI},
	}
}

var ErrEndpoint = errors.New("expected an HTTPS base URL, or an HTTP one on this computer or at a private network IP address, without credentials")

func BaseURL(endpoint string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" ||
		parsed.Scheme != "https" && !(parsed.Scheme == "http" && (Loopback(parsed) || PrivateNetwork(parsed))) {
		return nil, ErrEndpoint
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return nil, ErrEndpoint
	}
	for name := range query {
		switch strings.ToLower(name) {
		case "key", "api_key", "api-key", "apikey", "access_token", "access-token", "token", "pass" + "word", "secret", "sig", "signature", "authorization":
			return nil, ErrEndpoint
		}
	}
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = strings.TrimRight(parsed.RawPath, "/")
	parsed.RawQuery = query.Encode()
	parsed.ForceQuery = false
	return parsed, nil
}

func Loopback(endpoint *url.URL) bool {
	host := endpoint.Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// sharedAddresses is the range of carrier-grade NAT, which Tailscale's
// networks use too.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// PrivateNetwork reports whether endpoint's host is an IP address of a
// private network: 10/8, 172.16/12, 192.168/16, fc00::/7, link-local, or
// 100.64/10. A name is not, as it may resolve anywhere.
func PrivateNetwork(endpoint *url.URL) bool {
	addr, err := netip.ParseAddr(endpoint.Hostname())
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsPrivate() || addr.IsLinkLocalUnicast() || sharedAddresses.Contains(addr)
}

// Message is a message of a chat: an assistant's may call tools, and a
// "tool" message answers the call ToolCallID names.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Images go with a user's message, after its text (image.go).
	Images []Image `json:"-"`
}

// ToolCall is the model asking to call a function, its arguments JSON.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool is a function the model may call, its parameters a JSON schema.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type completion struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Tools    []Tool    `json:"tools,omitempty"`
	Stream   bool      `json:"stream"`
}

// Client talks to a model's endpoint over its Protocol, ProtocolOpenAI
// unless set.
type Client struct{ Endpoint, Key, Model, Protocol string }

// HTTPError is an endpoint's refusal of a request, by its status code;
// Keyless marks a request that went without a key.
type HTTPError struct {
	Code    int
	Message string
	Keyless bool
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d", e.Code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Code, e.Message)
}

var transport = func() *http.Transport {
	transport := netproxy.Transport().Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = 30 * time.Second
	return transport
}()

var httpClient = &http.Client{
	Transport: transport,
	Timeout:   3 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// apiVersion is the last segment of a base URL naming the API's version.
var apiVersion = regexp.MustCompile(`^v\d+(beta\d*)?$`)

func (client Client) request(ctx context.Context, method, route string, body io.Reader) (*http.Request, error) {
	base, err := BaseURL(client.Endpoint)
	if err != nil {
		return nil, err
	}
	// Anthropic's tools take the base URL without the API's version
	// (https://host/api) and add /v1: so does the client, when it has none.
	if client.Protocol == ProtocolAnthropic && !apiVersion.MatchString(path.Base(base.Path)) {
		base = base.JoinPath("v1")
	}
	request, err := http.NewRequestWithContext(ctx, method, base.JoinPath(route).String(), body)
	if err != nil {
		return nil, ErrEndpoint
	}
	if client.Protocol == ProtocolAnthropic {
		if client.Key != "" {
			request.Header.Set("x-api-key", client.Key)
		}
		request.Header.Set("anthropic-version", anthropicVersion)
	} else if client.Key != "" {
		if strings.HasSuffix(base.Hostname(), ".openai.azure.com") && strings.Contains(base.Path, "/deployments/") {
			request.Header.Set("api-key", client.Key)
		} else {
			request.Header.Set("Authorization", "Bearer "+client.Key)
		}
	}
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "text/event-stream")
	}
	return request, nil
}

func (client Client) do(request *http.Request) (*http.Response, error) {
	response, err := httpClient.Do(request)
	if err != nil {
		if request.Context().Err() != nil {
			return nil, request.Context().Err()
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, errors.New(client.SafeText(err.Error()))
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
	message := errorMessage(body)
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	if message == "" {
		return nil, &HTTPError{Code: response.StatusCode, Keyless: client.Key == ""}
	}
	return nil, &HTTPError{Code: response.StatusCode, Message: Limit(client.SafeText(message), 1000), Keyless: client.Key == ""}
}

func (client Client) SafeText(text string) string {
	if client.Key != "" {
		text = strings.ReplaceAll(text, client.Key, "[redacted]")
	}
	return Mask(text)
}

func (client Client) Models(ctx context.Context) ([]string, error) {
	request, err := client.request(ctx, http.MethodGet, "models", nil)
	if err != nil {
		return nil, err
	}
	if client.Protocol == ProtocolAnthropic {
		// Anthropic pages the list, 20 models a page unless asked.
		query := request.URL.Query()
		query.Set("limit", "1000")
		request.URL.RawQuery = query.Encode()
	}
	response, err := client.do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var result struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&result); err != nil {
		return nil, errors.New("invalid model list")
	}
	models := make(map[string]bool)
	for _, model := range result.Data {
		if model.ID != "" && len(model.ID) <= 256 && (client.Key == "" || !strings.Contains(model.ID, client.Key)) {
			models[model.ID] = true
		}
	}
	out := make([]string, 0, len(models))
	for model := range models {
		out = append(out, model)
	}
	sort.Strings(out)
	return out, nil
}

func (client Client) Stream(ctx context.Context, messages []Message, delta func(string)) error {
	_, err := client.StreamTools(ctx, messages, nil, delta)
	return err
}

// StreamTools streams the model's reply to messages, its text to delta,
// offering it tools; it returns the calls the model made of them.
func (client Client) StreamTools(ctx context.Context, messages []Message, tools []Tool, delta func(string)) ([]ToolCall, error) {
	route, read := "chat/completions", readStream
	var body []byte
	var err error
	switch client.Protocol {
	case ProtocolAnthropic:
		route, read = "messages", readAnthropicStream
		body, err = json.Marshal(anthropicBody(client.Model, messages, tools))
	case ProtocolResponses:
		route, read = "responses", readResponsesStream
		body, err = json.Marshal(responsesBody(client.Model, messages, tools))
	default:
		body, err = json.Marshal(completion{client.Model, messages, tools, true})
	}
	if err != nil {
		return nil, err
	}
	request, err := client.request(ctx, http.MethodPost, route, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	response, err := client.do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var calls []ToolCall
	if err := read(io.LimitReader(response.Body, 16<<20), delta, &calls); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New(Limit(client.SafeText(err.Error()), 1000))
	}
	return calls, nil
}
