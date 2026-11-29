package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain makes the test binary the bridge, when run as one, as the
// app's main does.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == BridgeFlag {
		if err := RunBridge(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const timeout = 10 * time.Second

var testTools = []Tool{
	{Name: "echo", Description: "Echoes its arguments.", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)},
	{Name: "wait", Description: "Waits until released or cancelled."},
	{Name: "big", Description: "Returns 1 MB."},
}

// fake is the tools' handler, which tests watch and steer.
type fake struct {
	release chan struct{} // ends the wait calls
	started chan string   // a wait call's id argument, as it starts
	ended   chan error    // a wait call's ctx.Err(), as it ends
	bigText string
}

func newFake() *fake {
	return &fake{
		release: make(chan struct{}),
		started: make(chan string, 10),
		ended:   make(chan error, 10),
		bigText: strings.Repeat("0123456789abcdef", 1<<16), // 1 MiB
	}
}

func (f *fake) handle(ctx context.Context, name string, args json.RawMessage) Result {
	var a struct {
		Text string `json:"text"`
	}
	json.Unmarshal(args, &a)
	switch name {
	case "echo":
		return Result{Text: a.Text}
	case "wait":
		f.started <- a.Text
		select {
		case <-f.release:
			f.ended <- nil
			return Result{Text: "released " + a.Text}
		case <-ctx.Done():
			f.ended <- ctx.Err()
			return Result{Text: "cancelled", IsError: true}
		}
	case "big":
		return Result{Text: f.bigText + a.Text}
	}
	return Result{Text: "?", IsError: true}
}

func listen(t *testing.T, f *fake) *Server {
	t.Helper()
	s, err := Listen(testTools, f.handle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if !strings.HasPrefix(s.Addr, "127.0.0.1:") || len(s.Token) != 64 {
		t.Fatalf("addr %q token %q", s.Addr, s.Token)
	}
	return s
}

// client speaks MCP to a bridge process, as a coding agent's tool does.
type client struct {
	t       *testing.T
	cmd     *exec.Cmd
	in      io.WriteCloser
	lines   chan []byte
	pending map[string]map[string]json.RawMessage
	done    chan error // the process's end
}

// startBridge starts exe as the bridge to s, with token in the
// environment.
func startBridge(t *testing.T, exe string, s *Server, token string) *client {
	t.Helper()
	command, args, env := s.Command(exe)
	cmd := exec.Command(command, args...)
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if token != s.Token {
		cmd.Env = append(cmd.Env, TokenEnv+"="+token)
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, cmd: cmd, in: in, lines: make(chan []byte, 100),
		pending: map[string]map[string]json.RawMessage{}, done: make(chan error, 1)}
	go func() {
		r := bufio.NewReader(out)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				c.lines <- line
			}
			if err != nil {
				close(c.lines)
				c.done <- cmd.Wait()
				return
			}
		}
	}()
	t.Cleanup(func() {
		in.Close()
		cmd.Process.Kill()
	})
	return c
}

func (c *client) send(v any) {
	c.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) request(id any, method string, params any) {
	c.t.Helper()
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	c.send(m)
}

func (c *client) notify(method string, params any) {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// next is the next line the server sends.
func (c *client) next(wait time.Duration) ([]byte, bool) {
	select {
	case line, ok := <-c.lines:
		return line, ok
	case <-time.After(wait):
		return nil, false
	}
}

// await is the response to id, keeping the others for later.
func (c *client) await(id any) map[string]json.RawMessage {
	c.t.Helper()
	key := idKey(mustJSON(id))
	deadline := time.Now().Add(timeout)
	for {
		if m, ok := c.pending[key]; ok {
			delete(c.pending, key)
			return m
		}
		line, ok := c.next(time.Until(deadline))
		if !ok {
			c.t.Fatalf("no response to %v", id)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(line, &m); err != nil {
			c.t.Fatalf("bad line %.200q: %v", line, err)
		}
		c.pending[idKey(m["id"])] = m
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// call calls a tool, returning its result.
func (c *client) call(id any, name string, args any) toolCallResult {
	c.t.Helper()
	c.request(id, "tools/call", map[string]any{"name": name, "arguments": args})
	return resultOf(c.t, c.await(id))
}

type toolCallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func resultOf(t *testing.T, m map[string]json.RawMessage) toolCallResult {
	t.Helper()
	if m["error"] != nil {
		t.Fatalf("error %s", m["error"])
	}
	var r toolCallResult
	if err := json.Unmarshal(m["result"], &r); err != nil || len(r.Content) != 1 || r.Content[0].Type != "text" {
		t.Fatalf("result %.300s: %v", m["result"], err)
	}
	return r
}

func errorCode(t *testing.T, m map[string]json.RawMessage) int {
	t.Helper()
	var e struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(m["error"], &e); err != nil {
		t.Fatalf("no error in %v", m)
	}
	return e.Code
}

// initialize does the handshake, returning the version the server chose.
func (c *client) initialize(version string) string {
	c.t.Helper()
	c.request(0, "initialize", map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "1"},
	})
	m := c.await(0)
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools struct {
				ListChanged *bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(m["result"], &r); err != nil {
		c.t.Fatalf("initialize: %s", m["result"])
	}
	if r.ServerInfo.Name != "finallyshell" || r.Capabilities.Tools.ListChanged == nil {
		c.t.Fatalf("initialize: %s", m["result"])
	}
	c.notify("notifications/initialized", nil)
	return r.ProtocolVersion
}

// wait is the bridge process's end.
func (c *client) wait() error {
	c.t.Helper()
	for range c.lines {
	}
	select {
	case err := <-c.done:
		return err
	case <-time.After(timeout):
		c.t.Fatal("the bridge did not end")
		return nil
	}
}

func self(t *testing.T) string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestBadToken(t *testing.T) {
	s := listen(t, newFake())
	// A wrong token closes the bridge even while stdin stays open. Do not
	// write a request here: closing with unread TCP data can cause a reset.
	c := startBridge(t, self(t), s, strings.Repeat("0", 64))
	select {
	case line, ok := <-c.lines:
		if ok {
			t.Fatalf("answered with a bad token: %s", line)
		}
	case <-time.After(timeout):
		t.Fatal("the bridge stayed open with a bad token")
	}
	if err := c.wait(); err != nil {
		t.Fatalf("bridge: %v", err)
	}
	// Nor a raw connection sending a request in place of the token.
	nc, err := net.Dial("tcp", s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	fmt.Fprintf(nc, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n")
	nc.SetReadDeadline(time.Now().Add(timeout))
	if n, err := nc.Read(make([]byte, 100)); err == nil {
		t.Fatalf("read %d bytes", n)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the connection stayed open")
	}
}

func TestNoTokenInEnv(t *testing.T) {
	cmd := exec.Command(self(t), BridgeFlag, "127.0.0.1:1")
	cmd.Env = append(os.Environ(), TokenEnv+"=")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), TokenEnv) {
		t.Fatalf("err %v, output %q", err, out)
	}
}

func TestProtocol(t *testing.T) {
	s := listen(t, newFake())
	c := startBridge(t, self(t), s, s.Token)
	for _, v := range []string{"2025-06-18", "2024-11-05", "2025-03-26", "2025-11-25"} {
		if got := c.initialize(v); got != v {
			t.Errorf("asked %s, got %s", v, got)
		}
	}
	latest := protocolVersions[len(protocolVersions)-1]
	if got := c.initialize("2099-01-01"); got != latest {
		t.Errorf("asked an unknown version, got %s", got)
	}

	c.request("p", "ping", nil)
	if m := c.await("p"); string(m["result"]) != "{}" {
		t.Errorf("ping: %v", m)
	}

	c.request(2, "tools/list", map[string]any{})
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(c.await(2)["result"], &list); err != nil || len(list.Tools) != 3 {
		t.Fatalf("tools/list: %v %v", list, err)
	}
	if list.Tools[0].Name != "echo" || list.Tools[0].Description == "" ||
		!strings.Contains(string(list.Tools[0].InputSchema), `"text"`) ||
		string(list.Tools[1].InputSchema) != `{"type":"object"}` {
		t.Errorf("tools: %+v", list.Tools)
	}

	if r := c.call(3, "echo", map[string]any{"text": "héllo\nworld"}); r.IsError || r.Content[0].Text != "héllo\nworld" {
		t.Errorf("echo: %+v", r)
	}
	if r := c.call(4, "nope", map[string]any{}); !r.IsError {
		t.Errorf("unknown tool: %+v", r)
	}

	c.request(5, "resources/list", nil)
	if code := errorCode(t, c.await(5)); code != -32601 {
		t.Errorf("unknown method: %d", code)
	}
	c.request(6, "tools/call", map[string]any{"arguments": map[string]any{}})
	if code := errorCode(t, c.await(6)); code != -32602 {
		t.Errorf("no name: %d", code)
	}
	c.request(7, "tools/call", "not an object")
	if code := errorCode(t, c.await(7)); code != -32602 {
		t.Errorf("bad params: %d", code)
	}

	// Unknown notifications are ignored, and a batch is answered as one.
	c.notify("notifications/whatever", map[string]any{})
	c.in.Write([]byte(`[{"jsonrpc":"2.0","id":8,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/x"},` +
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"echo","arguments":{"text":"b"}}}]` + "\n"))
	line, ok := c.next(timeout)
	if !ok {
		t.Fatal("no batch response")
	}
	var batch []map[string]json.RawMessage
	if err := json.Unmarshal(line, &batch); err != nil || len(batch) != 2 {
		t.Fatalf("batch: %s", line)
	}
	c.in.Write([]byte("{not json\n"))
	if code := errorCode(t, c.await(nil)); code != -32700 {
		t.Errorf("parse error: %d", code)
	}

	// Closing stdin ends the bridge cleanly.
	c.in.Close()
	if err := c.wait(); err != nil {
		t.Fatalf("bridge: %v", err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	f := newFake()
	s := listen(t, f)
	c := startBridge(t, self(t), s, s.Token)
	c.initialize("2025-06-18")
	c.request(1, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"text": "slow"}})
	<-f.started
	// The slow call runs while another comes and goes.
	if r := c.call(2, "echo", map[string]any{"text": "fast"}); r.Content[0].Text != "fast" {
		t.Fatalf("fast: %+v", r)
	}
	if len(c.pending) != 0 {
		t.Fatalf("the slow call answered first: %v", c.pending)
	}
	close(f.release)
	if r := resultOf(t, c.await(1)); r.IsError || r.Content[0].Text != "released slow" {
		t.Fatalf("slow: %+v", r)
	}
}

func TestCancelledNotification(t *testing.T) {
	f := newFake()
	s := listen(t, f)
	c := startBridge(t, self(t), s, s.Token)
	c.initialize("2025-06-18")
	c.request("call-1", "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"text": "a"}})
	<-f.started
	c.notify("notifications/cancelled", map[string]any{"requestId": "call-1", "reason": "user"})
	select {
	case err := <-f.ended:
		if err != context.Canceled {
			t.Fatalf("ctx: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("the handler's ctx did not end")
	}
	// The connection works on, and the cancelled call gets no response.
	c.request(2, "ping", nil)
	c.await(2)
	if line, ok := c.next(200 * time.Millisecond); ok {
		t.Fatalf("got %s", line)
	}
	if len(c.pending) != 0 {
		t.Fatalf("pending %v", c.pending)
	}
}

func TestCloseEndsCalls(t *testing.T) {
	f := newFake()
	s := listen(t, f)
	c := startBridge(t, self(t), s, s.Token)
	c.initialize("2025-06-18")
	c.request(1, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"text": "a"}})
	<-f.started
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-f.ended:
		if err != context.Canceled {
			t.Fatalf("ctx: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("the handler's ctx did not end")
	}
	// The bridge ends with the server, though its stdin stays open.
	if err := c.wait(); err != nil {
		t.Fatalf("bridge: %v", err)
	}
	s.Close()
	if _, err := net.DialTimeout("tcp", s.Addr, time.Second); err == nil {
		t.Fatal("still listening")
	}
}

func TestReconnect(t *testing.T) {
	f := newFake()
	s := listen(t, f)
	c := startBridge(t, self(t), s, s.Token)
	c.initialize("2025-06-18")
	c.request(1, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"text": "a"}})
	<-f.started
	// The tool stops its MCP server: the running call is cancelled.
	c.in.Close()
	select {
	case err := <-f.ended:
		if err != context.Canceled {
			t.Fatalf("ctx: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("the handler's ctx did not end")
	}
	if err := c.wait(); err != nil {
		t.Fatalf("bridge: %v", err)
	}
	// And starts it again.
	c2 := startBridge(t, self(t), s, s.Token)
	c2.initialize("2025-03-26")
	if r := c2.call(1, "echo", map[string]any{"text": "again"}); r.Content[0].Text != "again" {
		t.Fatalf("echo: %+v", r)
	}
}

func TestLargeMessages(t *testing.T) {
	f := newFake()
	s := listen(t, f)
	c := startBridge(t, self(t), s, s.Token)
	c.initialize("2025-06-18")
	arg := strings.Repeat("x", 1<<20) // a 1 MiB line in, 2 MiB out
	r := c.call(1, "big", map[string]any{"text": arg})
	if r.Content[0].Text != f.bigText+arg {
		t.Fatalf("got %d bytes", len(r.Content[0].Text))
	}
}

func TestConcurrentConnections(t *testing.T) {
	s := listen(t, newFake())
	var cs []*client
	for range 3 {
		cs = append(cs, startBridge(t, self(t), s, s.Token))
	}
	for i, c := range cs {
		c.initialize("2025-06-18")
		text := fmt.Sprint("conn ", i)
		if r := c.call(1, "echo", map[string]any{"text": text}); r.Content[0].Text != text {
			t.Fatalf("echo: %+v", r)
		}
	}
}
