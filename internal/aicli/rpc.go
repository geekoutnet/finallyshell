package aicli

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// rpcMessage is a JSON-RPC message, either way: a request (ID and Method),
// a notification (Method), or a response (ID, and Result or Error).
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("%s (%d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("%s (%d)", e.Message, e.Code)
}

// rpcAuthRequired is the Agent Client Protocol's error for an agent that
// needs its user to log in.
const rpcAuthRequired = -32000

// rpcConn speaks JSON-RPC, one message a line, over a tool's stdio: Codex's
// app-server (without the "jsonrpc" member) and ACP agents (with it).
type rpcConn struct {
	p       *proc
	version string // "2.0", or "" to leave the member out

	mu      sync.Mutex
	nextID  int
	pending map[string]chan *rpcMessage
	// queued are requests whose responses go to the inbox, in their
	// places among the notifications: a turn's.
	queued map[string]bool

	// handle answers the tool's requests, on the reader's goroutine; it
	// may push to inbox what the turn should hear of them.
	handle func(*rpcMessage) (any, *rpcError)
	// inbox has the tool's notifications, for the turn to read.
	inbox *queue[*rpcMessage]

	readDone chan struct{}
}

func newRPCConn(p *proc, version string, handle func(*rpcMessage) (any, *rpcError)) *rpcConn {
	c := &rpcConn{
		p:        p,
		version:  version,
		pending:  map[string]chan *rpcMessage{},
		queued:   map[string]bool{},
		handle:   handle,
		inbox:    newQueue[*rpcMessage](),
		readDone: make(chan struct{}),
	}
	return c
}

// listen starts reading the tool's messages.
func (c *rpcConn) listen() *rpcConn {
	go c.read()
	return c
}

func (c *rpcConn) read() {
	defer close(c.readDone)
	for line := range c.p.lines {
		var m rpcMessage
		if json.Unmarshal(line, &m) != nil {
			continue // not a message: a stray line some tools print
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			c.answer(&m) // in order, so that what it pushes keeps its place
		case m.Method != "":
			c.inbox.push(&m)
		case len(m.ID) > 0:
			c.mu.Lock()
			ch := c.pending[string(m.ID)]
			delete(c.pending, string(m.ID))
			queued := c.queued[string(m.ID)]
			delete(c.queued, string(m.ID))
			c.mu.Unlock()
			if ch != nil {
				ch <- &m
			} else if queued {
				c.inbox.push(&m)
			}
		}
	}
}

// answer replies to a request of the tool's.
func (c *rpcConn) answer(m *rpcMessage) {
	result, rerr := any(nil), &rpcError{Code: -32601, Message: "method not found: " + m.Method}
	if c.handle != nil {
		result, rerr = c.handle(m)
	}
	reply := rpcMessage{JSONRPC: c.version, ID: m.ID}
	if rerr != nil {
		reply.Error = rerr
	} else {
		data, err := json.Marshal(result)
		if err != nil {
			reply.Error = &rpcError{Code: -32603, Message: err.Error()}
		} else {
			reply.Result = data
		}
	}
	c.send(&reply)
}

func (c *rpcConn) send(m *rpcMessage) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.p.write(data)
}

// notify sends a notification.
func (c *rpcConn) notify(method string, params any) error {
	m := &rpcMessage{JSONRPC: c.version, Method: method}
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return err
		}
		m.Params = data
	}
	return c.send(m)
}

// call sends a request and waits for its response, decoding its result
// into result unless that is nil.
func (c *rpcConn) call(ctx context.Context, method string, params, result any) error {
	id, ch, err := c.start(method, params)
	if err != nil {
		return err
	}
	var m *rpcMessage
	select {
	case m = <-ch:
	case <-ctx.Done():
		c.drop(id)
		return ctx.Err()
	case <-c.readDone:
		select {
		case m = <-ch:
		default:
			c.drop(id)
			return c.exitError()
		}
	}
	return decodeResult(method, m, result)
}

func decodeResult(method string, m *rpcMessage, result any) error {
	if m.Error != nil {
		return m.Error
	}
	if result != nil && len(m.Result) > 0 {
		if err := json.Unmarshal(m.Result, result); err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
	}
	return nil
}

// exitError is the tool's having exited, once it has.
func (c *rpcConn) exitError() error {
	select {
	case <-c.p.done:
	case <-time.After(5 * time.Second):
	}
	return c.p.exitError()
}

// start sends a request, its response to come on the channel.
func (c *rpcConn) start(method string, params any) (string, <-chan *rpcMessage, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return "", nil, err
	}
	c.mu.Lock()
	id := strconv.Itoa(c.nextID)
	c.nextID++
	ch := make(chan *rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.send(&rpcMessage{JSONRPC: c.version, ID: json.RawMessage(id), Method: method, Params: data}); err != nil {
		c.drop(id)
		return "", nil, err
	}
	return id, ch, nil
}

func (c *rpcConn) drop(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// startQueued sends a request whose response comes to the inbox.
func (c *rpcConn) startQueued(method string, params any) (string, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	id := strconv.Itoa(c.nextID)
	c.nextID++
	c.queued[id] = true
	c.mu.Unlock()
	if err := c.send(&rpcMessage{JSONRPC: c.version, ID: json.RawMessage(id), Method: method, Params: data}); err != nil {
		c.mu.Lock()
		delete(c.queued, id)
		c.mu.Unlock()
		return "", err
	}
	return id, nil
}
