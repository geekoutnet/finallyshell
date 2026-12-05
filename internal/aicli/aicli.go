// Package aicli drives the coding agents' command-line tools installed on
// this computer (Claude Code, Codex CLI, Antigravity's agy, OpenCode, and
// any that speaks the Agent Client Protocol) as the AI assistant's model,
// in place of an HTTP API: each in its own machine interface, with no
// adapter or other program besides the tool itself.
//
//   - Claude Code: claude -p with stream-json input and output.
//   - Codex CLI: codex app-server, JSON-RPC over stdio.
//   - ACP (agy acp, opencode acp, gemini --acp, ...): the Agent Client
//     Protocol, JSON-RPC 2.0 over stdio.
//
// The tool thinks; the server is worked only through the MCP server the
// app gives it (package mcp), whose tools run on the session's server
// with the user's approval. The tool's own tools, which would act on
// this computer, are turned off or refused, and it runs in an empty
// folder of its own.
package aicli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"finallyshell/internal/ai"
)

// Kind is the machine interface a tool speaks.
type Kind string

const (
	KindClaude Kind = "claude" // claude -p --input-format stream-json --output-format stream-json
	KindCodex  Kind = "codex"  // codex app-server
	KindACP    Kind = "acp"    // the Agent Client Protocol
)

// Agent is a command-line tool the assistant can use.
type Agent struct {
	// ID names it in settings: "claude", "codex", "agy", "opencode",
	// "gemini", "qwen", or "custom" for the user's own ACP command.
	ID   string
	Name string // as it shows, "Claude Code"
	Kind Kind
	// Command is the program, looked up on PATH unless it is a path;
	// Args start its machine interface: ["acp"] for agy, nil for Claude
	// (its driver adds its own flags).
	Command string
	Args    []string
}

// Known are the tools the assistant knows, in the order the settings list
// them.
func Known() []Agent {
	return []Agent{
		{ID: "claude", Name: "Claude Code", Kind: KindClaude, Command: "claude"},
		{ID: "codex", Name: "Codex CLI", Kind: KindCodex, Command: "codex", Args: []string{"app-server"}},
		{ID: "agy", Name: "Antigravity CLI (agy)", Kind: KindACP, Command: "agy", Args: []string{"acp"}},
		{ID: "opencode", Name: "OpenCode", Kind: KindACP, Command: "opencode", Args: []string{"acp"}},
		{ID: "gemini", Name: "Gemini CLI", Kind: KindACP, Command: "gemini", Args: []string{"--acp"}},
		{ID: "qwen", Name: "Qwen Code", Kind: KindACP, Command: "qwen", Args: []string{"--acp"}},
	}
}

// KnownAgent is the known tool id, if there is one.
func KnownAgent(id string) (Agent, bool) {
	for _, agent := range Known() {
		if agent.ID == id {
			return agent, true
		}
	}
	return Agent{}, false
}

// Found is a tool as Detect found it on this computer.
type Found struct {
	Agent
	// Path is the program's absolute path; "" when it is not installed.
	Path string
	// Version is the first line of its --version, "" when unknown.
	Version string
	// Err says why it could not be checked, as a timeout.
	Err error
}

// Detect looks for the agents on this computer (PATH, and where the
// tools' installers put them), each with its version, in agents' order.
// It runs each program's --version, a few seconds at most each, at once.
func Detect(ctx context.Context, agents []Agent) []Found {
	return detect(ctx, agents)
}

// Model is a model a tool can use.
type Model struct {
	ID   string // as the tool takes it, "claude-sonnet-4-6"
	Name string // as it shows, "" for the ID
}

// MCPServer is the stdio MCP server the tool starts to work the server:
// the app's own program, as package mcp gives it.
type MCPServer struct {
	Name    string // "finallyshell": its tools show as mcp__finallyshell__run_command
	Command string
	Args    []string
	Env     map[string]string
}

// Options start a session of a tool.
type Options struct {
	Agent Agent
	Path  string // the program, as Found has it
	// Model is the model to use, "" for the tool's default.
	Model string
	// SystemPrompt goes after the tool's own instructions: what the app
	// tells the model of the server and of working it.
	SystemPrompt string
	// Dir is the folder the tool runs in: an empty one of the app's, so
	// that nothing of this computer's is in reach.
	Dir string
	// MCP is the server whose tools are the only ones the tool may use.
	MCP MCPServer
}

// EventKind is what an Event tells.
type EventKind int

const (
	// EventText is more of the reply: Text is the new part.
	EventText EventKind = iota
	// EventThinking is more of the model's reasoning, where the tool
	// shows it: Text is the new part.
	EventThinking
	// EventToolCall is a tool the model called, Text naming it: the MCP
	// server's (which the app also sees as the call itself) by the
	// server's own name for it, "run_command", or one of the tool's own,
	// refused.
	EventToolCall
	// EventRefused is one of the tool's own tools refused, as it would
	// act on this computer: Text names it.
	EventRefused
)

// Event is something a turn of a session tells as it goes.
type Event struct {
	Kind EventKind
	Text string
}

// Session is a conversation with a tool, its process running until
// Close.
type Session interface {
	// Models are the models the tool offers, as it lists them; nil when it
	// does not. Claude Code lists its own (aliases and the models its
	// settings name) when it starts.
	Models() []Model
	// Model is the model the session uses, "" for the tool's default.
	Model() string
	// SetModel has the next turns use the model id.
	SetModel(ctx context.Context, id string) error
	// Prompt sends the user's text, with images, as the next turn and
	// returns when the tool has finished replying, calling event, on
	// Prompt's goroutine, as the reply comes. Cancelling ctx stops the
	// turn: the session stays usable.
	Prompt(ctx context.Context, text string, images []ai.Image, event func(Event)) error
	// Close stops the tool's process.
	Close() error
}

// ErrNotLoggedIn is a tool that needs its user to log in first, in a
// terminal: the error wrapping it says how.
var ErrNotLoggedIn = errors.New("the tool is not logged in")

// ErrNoImages is a tool that takes no images in a prompt.
var ErrNoImages = errors.New("the tool takes no images")

// program is the program to run for path, or for command when path is
// empty: a name found as Detect finds it, on PATH or where the tools'
// installers put it, which a GUI app's PATH lacks (on macOS
// /usr/bin:/bin:/usr/sbin:/sbin); as given when it is nowhere, for the
// start to say so.
func program(path, command string) string {
	if path == "" {
		path = command
	}
	if p := findProgram(path); p != "" {
		return p
	}
	return path
}

// Start starts a session of the tool, its process running until the
// session is closed; ctx bounds only the start.
func Start(ctx context.Context, opt Options) (Session, error) {
	opt.Path = program(opt.Path, opt.Agent.Command)
	if opt.Path == "" {
		return nil, errors.New("aicli: no program to start")
	}
	if opt.Agent.Name == "" {
		opt.Agent.Name = opt.Agent.ID
	}
	if opt.Dir == "" {
		return nil, errors.New("aicli: no folder to run the tool in")
	}
	if opt.MCP.Command != "" && opt.MCP.Name == "" {
		return nil, errors.New("aicli: the MCP server has no name")
	}
	switch opt.Agent.Kind {
	case KindClaude:
		return startClaude(ctx, opt)
	case KindCodex:
		return startCodex(ctx, opt)
	case KindACP:
		return startACP(ctx, opt)
	}
	return nil, fmt.Errorf("aicli: unknown kind %q", opt.Agent.Kind)
}

// ListModels lists the models found's tool offers, starting it briefly
// where it has no other way; nil for a tool that lists none.
func ListModels(ctx context.Context, found Found) ([]Model, error) {
	found.Path = program(found.Path, found.Command)
	if found.Name == "" {
		found.Name = found.ID
	}
	switch found.Kind {
	case KindClaude:
		return listClaudeModels(ctx, found)
	case KindCodex:
		dir, err := os.MkdirTemp("", "finallyshell-models-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		return listCodexModels(ctx, found, dir)
	case KindACP:
		return listACPModels(ctx, found)
	}
	return nil, fmt.Errorf("aicli: unknown kind %q", found.Kind)
}

// ClaudeModels are the models Claude Code takes by alias: ListModels'
// list for a Claude Code that lists none.
func ClaudeModels() []Model {
	return []Model{{ID: "opus", Name: "Opus"}, {ID: "sonnet", Name: "Sonnet"}, {ID: "haiku", Name: "Haiku"}}
}
