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
	"encoding/json"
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

// Server is a running server: one tool at a time may connect, through
// the bridge, and call its tools.
type Server struct {
	// Addr is the loopback address it listens on, "127.0.0.1:port".
	Addr string
	// Token is what the bridge must send first.
	Token string
}

// Listen starts a server of the tools, calling handler.
func Listen(tools []Tool, handler Handler) (*Server, error) {
	panic("mcp: Listen not implemented")
}

// Command is how a tool starts the bridge to s: exe (the app's own
// program, os.Executable) with BridgeFlag and s.Addr, the token in env.
func (s *Server) Command(exe string) (command string, args []string, env map[string]string) {
	return exe, []string{BridgeFlag, s.Addr}, map[string]string{TokenEnv: s.Token}
}

// Close stops the server and ends its connections.
func (s *Server) Close() error {
	panic("mcp: Close not implemented")
}

// RunBridge relays stdin and stdout to the server at addr, sending the
// token from TokenEnv first, until either side closes. main calls it when
// its first argument is BridgeFlag, before anything else of the app.
func RunBridge(addr string) error {
	panic("mcp: RunBridge not implemented")
}
