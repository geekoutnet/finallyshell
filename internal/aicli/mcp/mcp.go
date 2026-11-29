// Package mcp serves the app's tools to a coding agent's command-line
// tool over the Model Context Protocol, implemented here (JSON-RPC 2.0:
// initialize, tools/list, tools/call, ping), with no library.
//
// The tool starts an MCP server as a program speaking on its stdin and
// stdout. That program is the app's own executable run with BridgeFlag:
// it relays its stdin and stdout to the running app over a loopback
// connection that a Server listens on, which a random token guards. The
// app's main handles BridgeFlag before anything else (RunBridge).
package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
)

// BridgeFlag, the first argument of the app's program, makes it the
// bridge: BridgeFlag, the server's address, then the environment
// variable holding the token (TokenEnv).
const BridgeFlag = "--mcp-bridge"

// TokenEnv is the variable the bridge reads the server's token from, out
// of the command line, where other users could read it.
const TokenEnv = "FINALLYSHELL_MCP_TOKEN"

// Tool is a tool the server offers.
type Tool struct {
	Name        string
	Description string
	// InputSchema is the JSON Schema of its arguments, an object.
	InputSchema json.RawMessage
}

// Result is a tool call's result.
type Result struct {
	Text string
	// IsError marks a call that failed, as the model should learn.
	IsError bool
}

// Handler runs a tool call, on a goroutine of the server's: ctx ends
// when the tool or the server goes away.
type Handler func(ctx context.Context, name string, args json.RawMessage) Result

// Server is a running server: the tool connects through the bridge, and
// calls its tools. Each connection is served on its own, as a tool may
// restart its MCP server.
type Server struct {
	// Addr is the loopback address it listens on, "127.0.0.1:port".
	Addr string
	// Token is what the bridge must send first.
	Token string

	ln      net.Listener
	tools   []Tool
	byName  map[string]bool
	handler Handler
	ctx     context.Context // ends with Close
	cancel  context.CancelFunc
	wg      sync.WaitGroup // the accept loop and the connections' readers

	mu     sync.Mutex
	conns  map[*conn]bool
	closed bool
	once   sync.Once
	err    error
}

// Listen starts a server of the tools, calling handler.
func Listen(tools []Tool, handler Handler) (*Server, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{
		Addr:    ln.Addr().String(),
		Token:   hex.EncodeToString(key),
		ln:      ln,
		tools:   tools,
		byName:  map[string]bool{},
		handler: handler,
		conns:   map[*conn]bool{},
	}
	for _, t := range tools {
		s.byName[t.Name] = true
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return // closed
		}
		c := newConn(s, nc)
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			nc.Close()
			return
		}
		s.conns[c] = true
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			c.serve()
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

// Command is how a tool starts the bridge to s: exe (the app's own
// program, os.Executable) with BridgeFlag and s.Addr, the token in env.
func (s *Server) Command(exe string) (command string, args []string, env map[string]string) {
	return exe, []string{BridgeFlag, s.Addr}, map[string]string{TokenEnv: s.Token}
}

// Close stops the server and ends its connections, cancelling the calls
// they run (it does not wait for the handlers to return). Calling it
// again does nothing.
func (s *Server) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.err = s.ln.Close()
		s.cancel()
		for c := range s.conns {
			c.nc.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
	return s.err
}

// RunBridge relays stdin and stdout to the server at addr, sending the
// token from TokenEnv first, until either side closes. main calls it when
// its first argument is BridgeFlag, before anything else of the app.
func RunBridge(addr string) error {
	return runBridge(addr, os.Getenv(TokenEnv), os.Stdin, os.Stdout)
}

func runBridge(addr, token string, in io.Reader, out io.Writer) error {
	if token == "" {
		return fmt.Errorf("mcp: %s is not set", TokenEnv)
	}
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer nc.Close()
	if _, err := io.WriteString(nc, token+"\n"); err != nil {
		return err
	}
	// The tool ending our stdin is its way to stop the server: pass the
	// end on, and keep relaying what the app still sends until it closes.
	up := make(chan error, 1)
	go func() {
		_, err := io.Copy(nc, in)
		if tc, ok := nc.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		up <- err
	}()
	down := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, nc)
		down <- err
	}()
	select {
	case err := <-down:
		// The app closed the connection (or stdout failed): stdin may
		// stay open, so do not wait for it.
		return ignoreClosed(err)
	case err := <-up:
		if err != nil && !isClosed(err) {
			return err
		}
		return ignoreClosed(<-down)
	}
}

func isClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) ||
		errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

func ignoreClosed(err error) error {
	if err == nil || isClosed(err) {
		return nil
	}
	// A reset by the app's end is its closing too.
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Op == "read" {
		return nil
	}
	return err
}
