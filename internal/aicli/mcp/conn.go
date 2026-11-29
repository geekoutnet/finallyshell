package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// serverVersion is what serverInfo says of the server.
const serverVersion = "1"

// protocolVersions are the MCP versions the server speaks, the latest
// last. Their differences (structured results, titles, ...) are all
// optional extras it does not use.
var protocolVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

// tokenTimeout is how long a new connection may take to send the token.
const tokenTimeout = 10 * time.Second

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// conn is a connection of the bridge's.
type conn struct {
	s      *Server
	nc     net.Conn
	ctx    context.Context // ends with the connection or the server
	cancel context.CancelFunc

	wmu sync.Mutex // one message at a time on nc

	mu    sync.Mutex
	calls map[string]*call // the running tools/call requests, by id
}

// call is a running tools/call.
type call struct {
	cancel    context.CancelFunc
	cancelled bool // by notifications/cancelled: it gets no response
}

func newConn(s *Server, nc net.Conn) *conn {
	c := &conn{s: s, nc: nc, calls: map[string]*call{}}
	c.ctx, c.cancel = context.WithCancel(s.ctx)
	return c
}

// serve reads the token, then messages until the connection ends.
func (c *conn) serve() {
	defer c.nc.Close()
	defer c.cancel()
	r := bufio.NewReaderSize(c.nc, 64<<10)
	c.nc.SetReadDeadline(time.Now().Add(tokenTimeout))
	line, err := r.ReadString('\n')
	if err != nil {
		return
	}
	line = strings.TrimRight(line, "\r\n")
	if subtle.ConstantTimeCompare([]byte(line), []byte(c.s.Token)) != 1 {
		return
	}
	c.nc.SetReadDeadline(time.Time{})
	for {
		// ReadBytes has no limit on a line's length, as a Scanner has.
		msg, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(msg)) > 0 {
			c.handleLine(msg)
		}
		if err != nil {
			return
		}
	}
}

// message is a JSON-RPC message from the client.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// response is a JSON-RPC response.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var null = json.RawMessage("null")

func errorResponse(id json.RawMessage, code int, msg string) *response {
	if len(id) == 0 {
		id = null
	}
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (c *conn) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if line[0] != '[' {
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			c.write(errorResponse(nil, codeParse, "parse error"))
			return
		}
		c.handle(m, func(r *response) { c.write(r) })
		return
	}
	// A batch: one array of the responses once all are in.
	var raws []json.RawMessage
	if err := json.Unmarshal(line, &raws); err != nil {
		c.write(errorResponse(nil, codeParse, "parse error"))
		return
	}
	if len(raws) == 0 {
		c.write(errorResponse(nil, codeInvalidRequest, "empty batch"))
		return
	}
	var (
		mu  sync.Mutex
		out []*response
		wg  sync.WaitGroup
	)
	collect := func(r *response) {
		mu.Lock()
		out = append(out, r)
		mu.Unlock()
		wg.Done()
	}
	for _, raw := range raws {
		var m message
		wg.Add(1)
		if err := json.Unmarshal(raw, &m); err != nil {
			collect(errorResponse(nil, codeInvalidRequest, "invalid request"))
			continue
		}
		c.handle(m, collect)
	}
	go func() {
		wg.Wait()
		var list []*response
		for _, r := range out {
			if r != nil {
				list = append(list, r)
			}
		}
		if len(list) > 0 {
			c.write(list)
		}
	}()
}

// handle answers m through reply, exactly once: with nil when there is
// nothing to send (a notification, a cancelled call). tools/call replies
// later, from the handler's goroutine.
func (c *conn) handle(m message, reply func(*response)) {
	isRequest := len(m.ID) > 0
	if m.Method == "" {
		if len(m.Result) == 0 && len(m.Error) == 0 {
			reply(errorResponse(m.ID, codeInvalidRequest, "invalid request"))
		} else {
			reply(nil) // a response: the server sends no requests
		}
		return
	}
	if !isRequest {
		if m.Method == "notifications/cancelled" {
			c.cancelCall(m.Params)
		}
		reply(nil) // initialized and the others need nothing
		return
	}
	ok := func(result any) { reply(&response{JSONRPC: "2.0", ID: m.ID, Result: result}) }
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(m.Params) > 0 && json.Unmarshal(m.Params, &p) != nil {
			reply(errorResponse(m.ID, codeInvalidParams, "invalid params"))
			return
		}
		ok(map[string]any{
			"protocolVersion": negotiate(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "finallyshell", "version": serverVersion},
		})
	case "ping":
		ok(struct{}{})
	case "tools/list":
		tools := make([]map[string]any, 0, len(c.s.tools))
		for _, t := range c.s.tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, map[string]any{
				"name": t.Name, "description": t.Description, "inputSchema": schema,
			})
		}
		ok(map[string]any{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
			reply(errorResponse(m.ID, codeInvalidParams, "invalid params: tools/call takes a name"))
			return
		}
		if !c.s.byName[p.Name] {
			ok(toolResult(Result{Text: fmt.Sprintf("unknown tool %q", p.Name), IsError: true}))
			return
		}
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		c.startCall(m.ID, p.Name, args, reply)
	default:
		reply(errorResponse(m.ID, codeMethodNotFound, "method not found: "+m.Method))
	}
}

// negotiate is the version to answer a client asking for v: v when the
// server speaks it, else its latest.
func negotiate(v string) string {
	for _, known := range protocolVersions {
		if v == known {
			return v
		}
	}
	return protocolVersions[len(protocolVersions)-1]
}

func toolResult(r Result) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": r.Text}},
		"isError": r.IsError,
	}
}

// idKey is the id as the calls map has it.
func idKey(id json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, id) != nil {
		return string(id)
	}
	return b.String()
}

func (c *conn) startCall(id json.RawMessage, name string, args json.RawMessage, reply func(*response)) {
	ctx, cancel := context.WithCancel(c.ctx)
	cl := &call{cancel: cancel}
	key := idKey(id)
	c.mu.Lock()
	c.calls[key] = cl
	c.mu.Unlock()
	go func() {
		defer cancel()
		res := c.run(ctx, name, args)
		c.mu.Lock()
		if c.calls[key] == cl {
			delete(c.calls, key)
		}
		cancelled := cl.cancelled
		c.mu.Unlock()
		if cancelled || c.ctx.Err() != nil {
			reply(nil)
			return
		}
		reply(&response{JSONRPC: "2.0", ID: id, Result: toolResult(res)})
	}()
}

// run calls the handler, a panic of its making an error result.
func (c *conn) run(ctx context.Context, name string, args json.RawMessage) (res Result) {
	defer func() {
		if p := recover(); p != nil {
			res = Result{Text: fmt.Sprintf("tool %s failed: %v", name, p), IsError: true}
		}
	}()
	return c.s.handler(ctx, name, args)
}

// cancelCall cancels the call notifications/cancelled names.
func (c *conn) cancelCall(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	c.mu.Lock()
	cl := c.calls[idKey(p.RequestID)]
	if cl != nil {
		cl.cancelled = true
	}
	c.mu.Unlock()
	if cl != nil {
		cl.cancel()
	}
}

// write sends v as one line. Errors end nothing here: a broken
// connection's reader sees them too.
func (c *conn) write(v any) {
	if r, ok := v.(*response); ok && r == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(errorResponse(nil, -32603, "internal error: "+err.Error()))
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.nc.Write(b)
}
