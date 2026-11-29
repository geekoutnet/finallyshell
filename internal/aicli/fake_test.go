package aicli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary plays the tools: run with fakeEnv set, TestMain runs
// the fake it names instead of the tests.
const (
	fakeEnv      = "FINALLYSHELL_AICLI_FAKE"
	fakeScenario = "FINALLYSHELL_AICLI_FAKE_SCENARIO"
	fakeRecord   = "FINALLYSHELL_AICLI_FAKE_RECORD" // a file the fake writes what it was given to
	fakeMCPLog   = "FINALLYSHELL_AICLI_FAKE_MCP_LOG"
	fakeChildPID = "FINALLYSHELL_AICLI_FAKE_CHILD_PID" // a file a fake's child writes its PID to
)

func TestMain(m *testing.M) {
	switch os.Getenv(fakeEnv) {
	case "":
		os.Exit(m.Run())
	case "version":
		fmt.Println("fake-tool 1.2.3")
		fmt.Println("second line")
	case "claude":
		fakeClaude()
	case "codex":
		fakeCodex()
	case "acp":
		fakeACP()
	case "mcp":
		fakeMCP()
	case "sleep":
		os.WriteFile(os.Getenv(fakeChildPID), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	default:
		fmt.Fprintln(os.Stderr, "unknown fake")
		os.Exit(2)
	}
	os.Exit(0)
}

// fakeIO is a fake tool's stdio: lines in, JSON lines out, and requests
// of its own whose responses it waits for.
type fakeIO struct {
	in      chan map[string]any
	mu      sync.Mutex
	out     *bufio.Writer
	nextID  int
	pending map[string]chan map[string]any
	version string
}

func newFakeIO(version string) *fakeIO {
	f := &fakeIO{in: make(chan map[string]any, 16), out: bufio.NewWriter(os.Stdout), pending: map[string]chan map[string]any{}, version: version}
	go func() {
		defer close(f.in)
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			// Responses to the fake's own requests.
			if _, hasMethod := m["method"]; !hasMethod && m["id"] != nil && f.version != "claude" {
				id := fmt.Sprint(m["id"])
				f.mu.Lock()
				ch := f.pending[id]
				delete(f.pending, id)
				f.mu.Unlock()
				if ch != nil {
					ch <- m
					continue
				}
			}
			f.in <- m
		}
	}()
	return f
}

func (f *fakeIO) send(m map[string]any) {
	if f.version == "2.0" {
		m["jsonrpc"] = "2.0"
	}
	data, _ := json.Marshal(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out.Write(data)
	f.out.WriteByte('\n')
	f.out.Flush()
}

func (f *fakeIO) reply(req map[string]any, result any) {
	f.send(map[string]any{"id": req["id"], "result": result})
}

func (f *fakeIO) notify(method string, params any) {
	f.send(map[string]any{"method": method, "params": params})
}

// request sends a request of the fake's and waits for its response.
func (f *fakeIO) request(method string, params any) map[string]any {
	f.mu.Lock()
	f.nextID++
	id := "900" + strconv.Itoa(f.nextID)
	ch := make(chan map[string]any, 1)
	f.pending[id] = ch
	f.mu.Unlock()
	n, _ := strconv.Atoi(id)
	f.send(map[string]any{"id": n, "method": method, "params": params})
	return <-ch
}

// record writes what the fake was given for the test to look at.
func record(v any) {
	if path := os.Getenv(fakeRecord); path != "" {
		data, _ := json.Marshal(v)
		os.WriteFile(path, data, 0o600)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// path is a value deep in a decoded JSON object.
func path(v any, keys ...string) any {
	for _, k := range keys {
		v = obj(v)[k]
	}
	return v
}

func crash() {
	fmt.Fprintln(os.Stderr, "boom: the fake crashed")
	os.Exit(3)
}

// fakeMCP is a tiny MCP server with one tool, echo, logging its calls.
func fakeMCP() {
	f := newFakeIO("2.0")
	for m := range f.in {
		switch str(m["method"]) {
		case "initialize":
			pv := str(path(m, "params", "protocolVersion"))
			if pv == "" {
				pv = "2025-06-18"
			}
			f.reply(m, map[string]any{"protocolVersion": pv, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "fake", "version": "1"}})
		case "tools/list":
			f.reply(m, map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "Echoes its text back.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}},
			}}})
		case "tools/call":
			text := str(path(m, "params", "arguments", "text"))
			if log := os.Getenv(fakeMCPLog); log != "" {
				if fl, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					fmt.Fprintf(fl, "%s %s\n", str(path(m, "params", "name")), text)
					fl.Close()
				}
			}
			f.reply(m, map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + text}}})
		default:
			if m["id"] != nil {
				f.reply(m, map[string]any{})
			}
		}
	}
}

// fakeClaude plays claude -p with stream-json.
func fakeClaude() {
	record(os.Args[1:])
	scenario := os.Getenv(fakeScenario)
	if scenario == "tree" {
		// A child of its own, as npm's node starts the tool's binary.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), fakeEnv+"=sleep")
		child.Start()
	}
	f := newFakeIO("claude")
	model := "default"
	for i, a := range os.Args {
		if a == "--model" && i+1 < len(os.Args) {
			model = os.Args[i+1]
		}
	}
	stream := func(event map[string]any) {
		f.send(map[string]any{"type": "stream_event", "event": event, "parent_tool_use_id": nil, "session_id": "s1"})
	}
	textBlock := func(index int, text ...string) {
		stream(map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "text", "text": ""}})
		for _, t := range text {
			stream(map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]any{"type": "text_delta", "text": t}})
		}
		stream(map[string]any{"type": "content_block_stop", "index": index})
	}
	result := func(subtype string, isError bool, text string, denials []any) {
		f.send(map[string]any{"type": "result", "subtype": subtype, "is_error": isError, "result": text, "session_id": "s1",
			"permission_denials": denials})
	}
	for m := range f.in {
		switch str(m["type"]) {
		case "control_request":
			req := obj(m["request"])
			resp := map[string]any{}
			switch str(req["subtype"]) {
			case "initialize":
				account := map[string]any{"tokenSource": "claude.ai", "apiProvider": "firstParty"}
				if scenario == "notloggedin" {
					account = map[string]any{"tokenSource": "none", "apiProvider": "firstParty"}
				}
				resp = map[string]any{"models": []any{
					map[string]any{"value": "default", "displayName": "Default (recommended)"},
					map[string]any{"value": "opus", "displayName": "Opus"},
					map[string]any{"value": "haiku", "displayName": "Haiku"},
				}, "account": account}
			case "set_model":
				model = str(req["model"])
				resp = map[string]any{"model": model}
			case "interrupt":
				// The turn in progress sees it below.
			}
			f.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": m["request_id"], "response": resp}})
		case "user":
			text := str(path(m, "message", "content"))
			f.send(map[string]any{"type": "system", "subtype": "init", "session_id": "s1", "model": model})
			switch text {
			case "crash":
				crash()
			case "auth":
				f.send(map[string]any{"type": "assistant", "error": "authentication_failed", "parent_tool_use_id": nil,
					"message": map[string]any{"id": "m0", "content": []any{map[string]any{"type": "text", "text": "Not logged in · Please run /login"}}}})
				result("success", true, "Not logged in · Please run /login", nil)
			case "slow":
				stream(map[string]any{"type": "message_start", "message": map[string]any{"id": "slow"}})
				stream(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text"}})
				stream(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "counting"}})
				// Until the interrupt comes.
				for m := range f.in {
					if str(m["type"]) == "control_request" && str(path(m, "request", "subtype")) == "interrupt" {
						f.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": m["request_id"], "response": map[string]any{}}})
						break
					}
				}
				result("error_during_execution", true, "", nil)
			default:
				stream(map[string]any{"type": "message_start", "message": map[string]any{"id": "m1"}})
				stream(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": ""}})
				stream(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Let me think"}})
				stream(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "name": "mcp__srv__run_command", "id": "t1"}})
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m1",
					"content": []any{map[string]any{"type": "tool_use", "name": "mcp__srv__run_command"}}}})
				// A subagent's text, which is not the reply.
				f.send(map[string]any{"type": "stream_event", "parent_tool_use_id": "t9", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "SUBAGENT"}}})
				stream(map[string]any{"type": "message_start", "message": map[string]any{"id": "m2"}})
				textBlock(0, "Hello ", "world")
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m2",
					"content": []any{map[string]any{"type": "text", "text": "Hello world"}}}})
				stream(map[string]any{"type": "message_start", "message": map[string]any{"id": "m3"}})
				textBlock(0, "on "+model)
				result("success", false, "ignored", []any{map[string]any{"tool_name": "Bash"}})
			}
		}
	}
}

// fakeCodex plays codex app-server.
func fakeCodex() {
	scenario := os.Getenv(fakeScenario)
	f := newFakeIO("")
	turns := 0
	for m := range f.in {
		params := obj(m["params"])
		switch str(m["method"]) {
		case "initialize":
			f.reply(m, map[string]any{"userAgent": "fake", "platformOs": "windows"})
		case "account/read":
			if scenario == "notloggedin" {
				f.reply(m, map[string]any{"account": nil, "requiresOpenaiAuth": true})
			} else {
				f.reply(m, map[string]any{"account": map[string]any{"type": "chatgpt"}, "requiresOpenaiAuth": true})
			}
		case "model/list":
			if str(params["cursor"]) == "" {
				f.reply(m, map[string]any{"data": []any{
					map[string]any{"id": "m1", "model": "m1", "displayName": "Model One"},
					map[string]any{"id": "hid", "model": "hid", "displayName": "Hidden", "hidden": true},
				}, "nextCursor": "p2"})
			} else {
				f.reply(m, map[string]any{"data": []any{map[string]any{"id": "m2", "model": "m2", "displayName": "m2"}}, "nextCursor": nil})
			}
		case "config/read":
			f.reply(m, map[string]any{"config": map[string]any{"mcp_servers": map[string]any{"other": map[string]any{"command": "x"}, "srv": map[string]any{}}}})
		case "thread/start":
			record(params)
			f.reply(m, map[string]any{"thread": map[string]any{"id": "th1"}, "model": "m1"})
		case "turn/start":
			turns++
			turn := "turn" + strconv.Itoa(turns)
			text := str(path(params, "input").([]any)[0].(map[string]any)["text"])
			model := str(params["model"])
			n := func(method string, p map[string]any) {
				p["threadId"] = "th1"
				if _, ok := p["turnId"]; !ok {
					p["turnId"] = turn
				}
				f.notify(method, p)
			}
			delta := func(item, text string) {
				n("item/agentMessage/delta", map[string]any{"itemId": item, "delta": text})
			}
			// Some of it before the response, as Codex does.
			n("turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
			f.reply(m, map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
			completed := func(status string, err any) {
				n("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": status, "error": err}})
			}
			switch text {
			case "crash":
				crash()
			case "auth":
				e := map[string]any{"message": "401 Unauthorized", "codexErrorInfo": map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 401}}}
				n("error", map[string]any{"error": e, "willRetry": false})
				completed("failed", e)
			case "slow":
				delta("a1", "counting")
				for m := range f.in {
					if str(m["method"]) == "turn/interrupt" {
						f.reply(m, map[string]any{})
						break
					}
				}
				completed("interrupted", nil)
			default:
				// A turn given up on, which this one passes over.
				n("item/agentMessage/delta", map[string]any{"turnId": "stale", "itemId": "x", "delta": "STALE"})
				n("item/reasoning/summaryTextDelta", map[string]any{"itemId": "r1", "delta": "Thinking"})
				delta("a1", "Hello ")
				delta("a1", "world")
				n("item/started", map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "c1", "server": "srv", "tool": "run_command"}})
				r := f.request("mcpServer/elicitation/request", map[string]any{"threadId": "th1", "turnId": turn, "serverName": "srv", "mode": "form",
					"_meta": map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_name": "run_command"}, "message": "Allow?"})
				if str(path(r, "result", "action")) != "accept" {
					delta("a2", " WRONG-MCP")
				}
				n("item/started", map[string]any{"item": map[string]any{"type": "commandExecution", "id": "c2", "command": "ls"}})
				r = f.request("item/commandExecution/requestApproval", map[string]any{"threadId": "th1", "turnId": turn, "itemId": "c2", "command": "ls"})
				if str(path(r, "result", "decision")) != "decline" {
					delta("a2", " WRONG-SHELL")
				}
				r = f.request("mcpServer/elicitation/request", map[string]any{"threadId": "th1", "turnId": turn, "serverName": "other", "mode": "form",
					"_meta": map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_name": "x"}, "message": "Allow?"})
				if str(path(r, "result", "action")) != "decline" {
					delta("a2", " WRONG-OTHER")
				}
				delta("a2", "on "+model)
				n("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "a3", "text": "Done"}})
				completed("completed", nil)
			}
		case "turn/interrupt":
			f.reply(m, map[string]any{})
		default:
			if m["id"] != nil {
				f.send(map[string]any{"id": m["id"], "error": map[string]any{"code": -32601, "message": "no " + str(m["method"])}})
			}
		}
	}
}

// fakeACP plays an ACP agent: agy-like, or OpenCode-like with
// FINALLYSHELL_AICLI_FAKE_SCENARIO=config.
func fakeACP() {
	scenario := os.Getenv(fakeScenario)
	f := newFakeIO("2.0")
	model := ""
	var given []any
	for m := range f.in {
		params := obj(m["params"])
		switch str(m["method"]) {
		case "initialize":
			caps := map[string]any{"sessionCapabilities": map[string]any{"close": map[string]any{}}}
			if scenario != "config" {
				caps["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}}}
			}
			f.reply(m, map[string]any{"protocolVersion": 1, "agentCapabilities": caps,
				"authMethods": []any{map[string]any{"id": "login", "name": "Log in"}}})
		case "session/new":
			given = append(given, params, os.Getenv("OPENCODE_CONFIG_CONTENT"))
			record(given)
			if scenario == "notloggedin" {
				f.send(map[string]any{"id": m["id"], "error": map[string]any{"code": -32000, "message": "Authentication required"}})
				continue
			}
			if scenario == "config" {
				f.reply(m, map[string]any{"sessionId": "S1", "configOptions": []any{
					map[string]any{"id": "mode", "type": "select", "currentValue": "x", "options": []any{}},
					map[string]any{"id": "model", "type": "select", "currentValue": "p/a", "options": []any{
						map[string]any{"value": "p/a", "name": "Model A"}, map[string]any{"value": "p/b", "name": "p/b"},
					}},
				}})
			} else {
				f.reply(m, map[string]any{"sessionId": "S1", "models": map[string]any{"currentModelId": "g-high",
					"availableModels": []any{map[string]any{"modelId": "g-high", "name": "G (High)"}, map[string]any{"modelId": "g-low", "name": "G (Low)"}}}})
			}
		case "session/set_model":
			model = str(params["modelId"])
			f.reply(m, map[string]any{})
		case "session/set_config_option":
			model = str(params["value"])
			f.reply(m, map[string]any{})
		case "session/close":
			f.reply(m, map[string]any{})
		case "session/prompt":
			text := str(path(params, "prompt").([]any)[0].(map[string]any)["text"])
			given = append(given, text)
			record(given)
			up := func(u map[string]any) {
				f.notify("session/update", map[string]any{"sessionId": "S1", "update": u})
			}
			chunk := func(kind, text string) {
				up(map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}})
			}
			if strings.HasSuffix(text, "crash") {
				crash()
			}
			if strings.HasSuffix(text, "slow") {
				chunk("agent_message_chunk", "counting")
				for m := range f.in {
					if str(m["method"]) == "session/cancel" {
						break
					}
				}
				f.reply(m, map[string]any{"stopReason": "cancelled"})
				continue
			}
			chunk("agent_thought_chunk", "Hmm")
			chunk("agent_message_chunk", "Hello ")
			up(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "c1", "title": "mcp__srv__run_command", "kind": "other", "status": "pending"})
			perm := func(call map[string]any) string {
				r := f.request("session/request_permission", map[string]any{"sessionId": "S1", "toolCall": call, "options": []any{
					map[string]any{"optionId": "yes", "kind": "allow_once", "name": "Allow"},
					map[string]any{"optionId": "always", "kind": "allow_always", "name": "Always"},
					map[string]any{"optionId": "no", "kind": "reject_once", "name": "Reject"},
				}})
				return str(path(r, "result", "outcome", "optionId"))
			}
			if perm(map[string]any{"toolCallId": "c1", "title": "mcp__srv__run_command", "kind": "other"}) != "yes" {
				chunk("agent_message_chunk", " WRONG-MCP")
			}
			up(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "c2", "title": "ls", "kind": "execute", "status": "pending"})
			if perm(map[string]any{"toolCallId": "c2", "title": "ls", "kind": "execute"}) != "no" {
				chunk("agent_message_chunk", " WRONG-SHELL")
			}
			// A command that looks like the server's tool is still a command.
			if perm(map[string]any{"toolCallId": "c3", "title": "srv_run; rm -rf ~", "kind": "other"}) != "no" {
				chunk("agent_message_chunk", " WRONG-SPOOF")
			}
			if r := f.request("fs/read_text_file", map[string]any{"sessionId": "S1", "path": "/etc/passwd"}); r["error"] == nil {
				chunk("agent_message_chunk", " WRONG-FS")
			}
			chunk("agent_message_chunk", "world on "+model)
			f.reply(m, map[string]any{"stopReason": "end_turn"})
		default:
			if m["id"] != nil {
				f.send(map[string]any{"id": m["id"], "error": map[string]any{"code": -32601, "message": "no " + str(m["method"])}})
			}
		}
	}
}
