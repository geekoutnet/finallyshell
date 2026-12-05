package aicli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLive asks each installed tool, with FINALLYSHELL_TEST_AICLI=1, one
// short prompt that makes its model call the echo tool of an MCP server
// the test binary plays: the call must reach the server and the reply
// stream, the system prompt shape it. It uses the tools' logins and their
// subscriptions. FINALLYSHELL_TEST_AICLI_ONLY=claude,codex picks tools;
// FINALLYSHELL_TEST_AICLI_MODEL_<ID> a tool's model (Claude: haiku).
func TestLive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_AICLI") != "1" {
		t.Skip("set FINALLYSHELL_TEST_AICLI=1 to ask the installed tools")
	}
	only := os.Getenv("FINALLYSHELL_TEST_AICLI_ONLY")
	var agents []Agent
	for _, a := range Known() {
		if only == "" || strings.Contains(","+only+",", ","+a.ID+",") {
			agents = append(agents, a)
		}
	}
	for _, found := range Detect(context.Background(), agents) {
		t.Run(found.ID, func(t *testing.T) {
			if found.Path == "" {
				t.Skip("not installed")
			}
			t.Logf("%s at %s, %s", found.Name, found.Path, found.Version)
			liveTurn(t, found)
		})
	}
}

func liveTurn(t *testing.T, found Found) {
	log := filepath.Join(t.TempDir(), "mcp.log")
	model := os.Getenv("FINALLYSHELL_TEST_AICLI_MODEL_" + strings.ToUpper(found.ID))
	if model == "" && found.ID == "claude" {
		model = "haiku"
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
	defer stop()
	s, err := Start(ctx, Options{
		Agent:        found.Agent,
		Path:         found.Path,
		Model:        model,
		Dir:          t.TempDir(),
		SystemPrompt: "You are testing a tool connection. End every reply with the word PINEAPPLE.",
		MCP: MCPServer{
			Name:    "finallyshell",
			Command: os.Args[0],
			Env:     map[string]string{fakeEnv: "mcp", fakeMCPLog: log},
		},
	})
	if errors.Is(err, ErrNotLoggedIn) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Logf("%d models, model %q", len(s.Models()), s.Model())

	var text, thinking strings.Builder
	var calls, refused []string
	start := time.Now()
	err = s.Prompt(ctx, "Call the echo tool once with the text ping-42, then tell me in one short sentence what it returned.", nil, func(ev Event) {
		switch ev.Kind {
		case EventText:
			text.WriteString(ev.Text)
		case EventThinking:
			thinking.WriteString(ev.Text)
		case EventToolCall:
			calls = append(calls, ev.Text)
		case EventRefused:
			refused = append(refused, ev.Text)
		}
	})
	t.Logf("after %v: calls %q, refused %q, %d bytes of thinking", time.Since(start).Round(time.Second), calls, refused, thinking.Len())
	t.Logf("reply: %q", text.String())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	t.Logf("MCP server log: %q", data)
	if !strings.Contains(string(data), "echo ping-42") {
		t.Error("the call did not reach the MCP server")
	}
	if !containsString(calls, "echo") {
		t.Errorf("no echo tool call was told: %q", calls)
	}
	if text.Len() == 0 {
		t.Error("no reply")
	}
	if !strings.Contains(strings.ToUpper(text.String()), "PINEAPPLE") {
		t.Error("the reply does not follow the system prompt")
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
