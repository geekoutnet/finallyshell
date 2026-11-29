package aicli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// notLoggedIn is the error for a tool its user has to log in to, saying
// how.
func notLoggedIn(agent Agent, detail string) error {
	how := loginHint(agent)
	if detail != "" {
		return fmt.Errorf("%s: %w (%s): %s", agent.Name, ErrNotLoggedIn, detail, how)
	}
	return fmt.Errorf("%s: %w: %s", agent.Name, ErrNotLoggedIn, how)
}

func loginHint(agent Agent) string {
	switch agent.ID {
	case "claude":
		return "run `claude` once in a terminal and log in (/login)"
	case "codex":
		return "run `codex login` in a terminal"
	case "agy":
		return "run `agy` once in a terminal and log in"
	case "opencode":
		return "run `opencode auth login` in a terminal"
	case "gemini":
		return "run `gemini` once in a terminal and log in"
	case "qwen":
		return "run `qwen` once in a terminal and log in"
	}
	cmd := agent.Command
	if cmd == "" {
		cmd = agent.Name
	}
	return "run `" + cmd + "` once in a terminal and log in"
}

// eventMethod is a notification the driver itself queues for the turn:
// an Event its reader saw in answering a request of the tool's.
const eventMethod = "finallyshell/event"

func eventMessage(kind EventKind, text string) *rpcMessage {
	data, _ := json.Marshal(Event{Kind: kind, Text: text})
	return &rpcMessage{Method: eventMethod, Params: data}
}

func decodeEvent(m *rpcMessage) Event {
	var ev Event
	json.Unmarshal(m.Params, &ev)
	return ev
}

// mcpToolName is the MCP server's tool a tool's own name for a call
// names, as it shows ("run_command" of "mcp__finallyshell__run_command",
// "finallyshell_run_command" or "finallyshell.run_command"), and whether
// it is the server's at all.
func mcpToolName(server, name string) (string, bool) {
	if server == "" {
		return name, false
	}
	for _, prefix := range []string{"mcp__" + server + "__", server + "__", server + "_", server + ".", server + "/", server + ":"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok && rest != "" {
			return rest, true
		}
	}
	return name, false
}

// separator is what goes between two parts of a reply: a paragraph break
// once some text came.
type separator struct{ started, pending bool }

// next is the text to send for a new part.
func (s *separator) next(text string) string {
	if text == "" {
		return ""
	}
	if s.pending && s.started {
		s.pending = false
		if !strings.HasPrefix(text, "\n") {
			text = "\n\n" + text
		}
	}
	s.started = true
	s.pending = false
	return text
}

// part says that a new part begins.
func (s *separator) part() { s.pending = true }
