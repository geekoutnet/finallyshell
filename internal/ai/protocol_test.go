package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// sse writes each JSON payload as an event named by its type.
func sse(payloads ...string) string {
	var out strings.Builder
	for _, payload := range payloads {
		var event struct{ Type string }
		json.Unmarshal([]byte(payload), &event)
		out.WriteString("event: " + event.Type + "\ndata: " + payload + "\n\n")
	}
	return out.String()
}

func sameJSON(t *testing.T, name string, got, want []byte) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("%s: got invalid JSON %s", name, got)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatalf("%s: want invalid JSON %s", name, want)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s:\n got %s\nwant %s", name, got, want)
	}
}

// protocolServer answers each protocol's routes, replying to a stream by
// the model it asks for, and keeps the last request of each route.
type protocolServer struct {
	*httptest.Server
	mu      sync.Mutex
	headers map[string]http.Header
	queries map[string]string
	bodies  map[string][]byte
	streams map[string]string
	denied  string
}

func newProtocolServer(t *testing.T, streams map[string]string, denied string) *protocolServer {
	server := &protocolServer{headers: map[string]http.Header{}, queries: map[string]string{}, bodies: map[string][]byte{}, streams: streams, denied: denied}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		server.mu.Lock()
		server.headers[r.URL.Path] = r.Header.Clone()
		server.queries[r.URL.Path] = r.URL.RawQuery
		server.bodies[r.URL.Path] = body
		server.mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"claude-b","display_name":"B"},{"id":"claude-a","display_name":"A"},{"id":"claude-b"}],"has_more":false}`)
		case "/v1/messages", "/v1/responses":
			var request struct{ Model string }
			json.Unmarshal(body, &request)
			if request.Model == "denied" {
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, server.denied)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, server.streams[request.Model])
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func (server *protocolServer) last(path string) (http.Header, string, []byte) {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.headers[path], server.queries[path], server.bodies[path]
}

// conversation holds every kind of message the app sends.
var conversation = []Message{
	{Role: "system", Content: "You are helpful."},
	{Role: "system", Content: "Be brief."},
	{Role: "user", Content: "check uptime"},
	{Role: "assistant", Content: "Running it.", ToolCalls: []ToolCall{
		{ID: "call_1", Type: "function", Function: FunctionCall{Name: "run_command", Arguments: `{"command":"uptime"}`}},
		{ID: "call_2", Type: "function", Function: FunctionCall{Name: "run_command"}},
	}},
	{Role: "tool", ToolCallID: "call_1", Content: "up 3 days"},
	{Role: "tool", ToolCallID: "call_2", Content: ""},
	{Role: "user", Content: "thanks"},
	{Role: "user", Content: ""},
	{Role: "assistant"},
}

type streamCase struct {
	model, text, failure string
	calls                []ToolCall
}

func runStreams(t *testing.T, client Client, cases []streamCase) {
	t.Helper()
	for _, sample := range cases {
		t.Run(sample.model, func(t *testing.T) {
			client := client
			client.Model = sample.model
			var output strings.Builder
			calls, err := client.StreamTools(context.Background(), []Message{{Role: "user", Content: "hi"}}, []Tool{RunCommandTool}, func(text string) { output.WriteString(text) })
			if output.String() != sample.text {
				t.Errorf("text = %q, want %q", output.String(), sample.text)
			}
			if sample.failure == "" && err != nil || sample.failure != "" && (err == nil || !strings.Contains(err.Error(), sample.failure)) {
				t.Errorf("err = %v, want %q", err, sample.failure)
			}
			if err != nil && strings.Contains(err.Error(), client.Key) {
				t.Errorf("err leaks the key: %v", err)
			}
			if sample.failure == "" && !reflect.DeepEqual(calls, sample.calls) {
				t.Errorf("calls = %+v, want %+v", calls, sample.calls)
			}
		})
	}
}

func command(id, arguments string) ToolCall {
	return ToolCall{ID: id, Type: "function", Function: FunctionCall{Name: "run_command", Arguments: arguments}}
}

func TestProtocolPresets(t *testing.T) {
	presets := Presets()
	if last := presets[len(presets)-1]; last != (Preset{"custom", "", "", ProtocolOpenAI}) {
		t.Fatalf("last preset = %+v", last)
	}
	var anthropic bool
	for _, preset := range presets {
		if preset.ID == "custom" {
			continue
		}
		t.Run(preset.ID, func(t *testing.T) {
			client := Client{Endpoint: preset.Endpoint, Key: "test-key", Model: "model", Protocol: preset.Protocol}
			request, err := client.request(context.Background(), http.MethodPost, "x", nil)
			if err != nil {
				t.Fatal(err)
			}
			auth, apiKey, version := request.Header.Get("Authorization"), request.Header.Get("x-api-key"), request.Header.Get("anthropic-version")
			switch preset.Protocol {
			case ProtocolAnthropic:
				anthropic = true
				if preset.Endpoint != "https://api.anthropic.com/v1" || auth != "" || apiKey != "test-key" || version != "2023-06-01" {
					t.Errorf("anthropic headers: Authorization %q, x-api-key %q, anthropic-version %q", auth, apiKey, version)
				}
			case ProtocolOpenAI:
				if auth != "Bearer test-key" || apiKey != "" || version != "" {
					t.Errorf("openai headers: Authorization %q, x-api-key %q, anthropic-version %q", auth, apiKey, version)
				}
			default:
				t.Errorf("protocol %q", preset.Protocol)
			}
			if request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Accept") != "text/event-stream" {
				t.Errorf("POST headers %v", request.Header)
			}
		})
	}
	if !anthropic {
		t.Error("no Anthropic preset")
	}
	for _, protocol := range []string{ProtocolOpenAI, ProtocolResponses, ProtocolAnthropic} {
		request, err := Client{Endpoint: "https://example.com/v1", Protocol: protocol}.request(context.Background(), http.MethodGet, "models", nil)
		if err != nil || request.Header.Get("Authorization") != "" || request.Header.Get("x-api-key") != "" || request.Header.Get("api-key") != "" {
			t.Errorf("keyless %q request sent a key: %v, %v", protocol, request.Header, err)
		}
	}
}

// TestAnthropicBaseURL: a base URL without the API's version, as Anthropic's
// own tools take it (https://host/api), gets /v1, as theirs add it; one with
// a version keeps it.
func TestAnthropicBaseURL(t *testing.T) {
	for base, want := range map[string]string{
		"https://relay.example.com/api":       "https://relay.example.com/api/v1/messages",
		"https://relay.example.com/api/":      "https://relay.example.com/api/v1/messages",
		"https://api.anthropic.com":           "https://api.anthropic.com/v1/messages",
		"https://api.anthropic.com/v1":        "https://api.anthropic.com/v1/messages",
		"https://relay.example.com/claude/v2": "https://relay.example.com/claude/v2/messages",
	} {
		request, err := Client{Endpoint: base, Protocol: ProtocolAnthropic}.request(context.Background(), http.MethodPost, "messages", nil)
		if err != nil || request.URL.String() != want {
			t.Errorf("%s: %v, %v; want %s", base, request.URL, err, want)
		}
	}
	// OpenAI's base URLs carry their version already: none is added.
	request, _ := Client{Endpoint: "https://relay.example.com/api"}.request(context.Background(), http.MethodPost, "chat/completions", nil)
	if request.URL.String() != "https://relay.example.com/api/chat/completions" {
		t.Errorf("OpenAI: %v", request.URL)
	}
}

func TestAnthropicClient(t *testing.T) {
	server := newProtocolServer(t, map[string]string{
		"text": sse(
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[]}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"ping"}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello, "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`),
		"tool": sse(
			`{"type":"message_start","message":{"id":"msg_2"}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me check."}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Checking."}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"run_command","input":{}}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"command\": \"upt"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"ime\"}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_2","name":"run_command","input":{}}}`,
			`{"type":"content_block_stop","index":3}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`),
		"error": sse(
			`{"type":"message_start","message":{"id":"msg_3"}}`,
			`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`),
		"leak": sse(`{"type":"error","error":{"type":"invalid_request_error","message":"bad key fixture-key"}}`),
		"truncated": sse(
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`),
	}, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	client := Client{Endpoint: server.URL + "/v1", Key: "fixture-key", Protocol: ProtocolAnthropic}

	models, err := client.Models(context.Background())
	headers, query, _ := server.last("/v1/models")
	if err != nil || strings.Join(models, ",") != "claude-a,claude-b" || query != "limit=1000" ||
		headers.Get("x-api-key") != "fixture-key" || headers.Get("anthropic-version") != "2023-06-01" || headers.Get("Authorization") != "" {
		t.Fatalf("models %v, %v; query %q; headers %v", models, err, query, headers)
	}

	client.Model = "text"
	if _, err := client.StreamTools(context.Background(), conversation, []Tool{RunCommandTool}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	headers, _, body := server.last("/v1/messages")
	if headers.Get("x-api-key") != "fixture-key" || headers.Get("anthropic-version") != "2023-06-01" || headers.Get("Authorization") != "" ||
		headers.Get("Content-Type") != "application/json" || headers.Get("Accept") != "text/event-stream" {
		t.Errorf("stream headers %v", headers)
	}
	tools, _ := json.Marshal([]map[string]any{{"name": "run_command", "description": RunCommandTool.Function.Description, "input_schema": RunCommandTool.Function.Parameters}})
	sameJSON(t, "body", body, []byte(`{"model":"text","max_tokens":8192,"system":"You are helpful.\n\nBe brief.","stream":true,"tools":`+string(tools)+`,"messages":[
		{"role":"user","content":"check uptime"},
		{"role":"assistant","content":[
			{"type":"text","text":"Running it."},
			{"type":"tool_use","id":"call_1","name":"run_command","input":{"command":"uptime"}},
			{"type":"tool_use","id":"call_2","name":"run_command","input":{}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"call_1","content":"up 3 days"},
			{"type":"tool_result","tool_use_id":"call_2"},
			{"type":"text","text":"thanks"}]}]}`))

	// Without tools or a system prompt, neither is sent.
	if err := client.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	_, _, body = server.last("/v1/messages")
	sameJSON(t, "plain body", body, []byte(`{"model":"text","max_tokens":8192,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))

	runStreams(t, client, []streamCase{
		{model: "text", text: "Hello, world"},
		{model: "tool", text: "Checking.", calls: []ToolCall{command("toolu_1", `{"command": "uptime"}`), command("toolu_2", "{}")}},
		{model: "error", failure: "Overloaded"},
		{model: "leak", failure: "bad key [redacted]"},
		{model: "truncated", text: "partial", failure: "unexpected EOF"},
	})

	for _, key := range []string{"", "fixture-key"} {
		err := Client{Endpoint: client.Endpoint, Key: key, Model: "denied", Protocol: ProtocolAnthropic}.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(string) {})
		var refused *HTTPError
		if !errors.As(err, &refused) || refused.Code != http.StatusUnauthorized || refused.Keyless != (key == "") || err.Error() != "HTTP 401: invalid x-api-key" {
			t.Errorf("key %q: %#v", key, err)
		}
		if headers, _, _ := server.last("/v1/messages"); key == "" && (headers.Get("x-api-key") != "" || headers.Get("Authorization") != "") {
			t.Errorf("keyless request sent a key: %v", headers)
		}
	}
}

func TestResponsesClient(t *testing.T) {
	server := newProtocolServer(t, map[string]string{
		"text": sse(
			`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`,
			`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"Hello, "}`,
			`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"world"}`,
			`{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"Hello, world"}`,
			`{"type":"response.completed","response":{"id":"resp_1","status":"completed"}}`),
		"tool": sse(
			`{"type":"response.created","response":{"id":"resp_2"}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`,
			`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"delta":"thinking"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"run_command","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"{\"command\":"}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"\"uptime\"}"}`,
			`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":1,"arguments":"{\"command\":\"uptime\"}"}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"run_command","arguments":"{\"command\":\"uptime\"}"}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"run_command","arguments":""}}`,
			`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"run_command","arguments":""}}`,
			`{"type":"response.completed","response":{"id":"resp_2","status":"completed"}}`),
		"failed": sse(
			`{"type":"response.created","response":{"id":"resp_3"}}`,
			`{"type":"response.failed","response":{"id":"resp_3","status":"failed","error":{"code":"server_error","message":"The model failed"}}}`),
		"incomplete": sse(
			`{"type":"response.output_text.delta","output_index":0,"delta":"cut"}`,
			`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`),
		"error":     sse(`{"type":"error","code":"rate_limit_exceeded","message":"Rate limited for fixture-key","param":null}`),
		"truncated": sse(`{"type":"response.output_text.delta","output_index":0,"delta":"partial"}`),
	}, `{"error":{"message":"missing key","type":"invalid_request_error"}}`)
	client := Client{Endpoint: server.URL + "/v1", Key: "fixture-key", Protocol: ProtocolResponses}

	client.Model = "text"
	if _, err := client.StreamTools(context.Background(), conversation, []Tool{RunCommandTool}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	headers, _, body := server.last("/v1/responses")
	if headers.Get("Authorization") != "Bearer fixture-key" || headers.Get("x-api-key") != "" || headers.Get("anthropic-version") != "" {
		t.Errorf("stream headers %v", headers)
	}
	tools, _ := json.Marshal([]map[string]any{{"type": "function", "name": "run_command", "description": RunCommandTool.Function.Description, "parameters": RunCommandTool.Function.Parameters, "strict": false}})
	sameJSON(t, "body", body, []byte(`{"model":"text","instructions":"You are helpful.\n\nBe brief.","stream":true,"store":false,"tools":`+string(tools)+`,"input":[
		{"role":"user","content":"check uptime"},
		{"role":"assistant","content":"Running it."},
		{"type":"function_call","call_id":"call_1","name":"run_command","arguments":"{\"command\":\"uptime\"}"},
		{"type":"function_call","call_id":"call_2","name":"run_command","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"up 3 days"},
		{"type":"function_call_output","call_id":"call_2","output":""},
		{"role":"user","content":"thanks"}]}`))

	if err := client.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	_, _, body = server.last("/v1/responses")
	sameJSON(t, "plain body", body, []byte(`{"model":"text","stream":true,"store":false,"input":[{"role":"user","content":"hi"}]}`))

	runStreams(t, client, []streamCase{
		{model: "text", text: "Hello, world"},
		{model: "tool", calls: []ToolCall{command("call_1", `{"command":"uptime"}`), command("call_2", "{}")}},
		{model: "failed", failure: "The model failed"},
		{model: "incomplete", text: "cut", failure: "max_output_tokens"},
		{model: "error", failure: "Rate limited for [redacted]"},
		{model: "truncated", text: "partial", failure: "unexpected EOF"},
	})

	// The models list and a keyless request are as for chat completions.
	keyless := Client{Endpoint: client.Endpoint, Model: "denied", Protocol: ProtocolResponses}
	models, err := keyless.Models(context.Background())
	headers, query, _ := server.last("/v1/models")
	if err != nil || strings.Join(models, ",") != "claude-a,claude-b" || query != "" || headers.Get("Authorization") != "" {
		t.Errorf("models %v, %v; query %q; headers %v", models, err, query, headers)
	}
	err = keyless.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(string) {})
	var refused *HTTPError
	if !errors.As(err, &refused) || refused.Code != http.StatusUnauthorized || !refused.Keyless || err.Error() != "HTTP 401: missing key" {
		t.Errorf("keyless: %#v", err)
	}
	if headers, _, _ := server.last("/v1/responses"); headers.Get("Authorization") != "" || headers.Get("x-api-key") != "" {
		t.Errorf("keyless request sent a key: %v", headers)
	}
}
