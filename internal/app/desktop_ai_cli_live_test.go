package app

import (
	"os"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/aicli"
	"finallyshell/internal/aicli/mcp"
	"finallyshell/internal/config"
)

// TestMain lets the test binary be the MCP bridge, as the app's program
// is: the tools the live tests start run it.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == mcp.BridgeFlag {
		if err := mcp.RunBridge(os.Args[2]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestDesktopAICLILive asks the command-line tools installed on this
// computer, as the assistant does, to run a command on the testbox: the
// tool calls run_command through the app's real MCP bridge, the command
// runs on the server over SSH, and its result goes back to the tool.
// FINALLYSHELL_TEST_AICLI=1 and the testbox's FINALLYSHELL_TEST_SSH run
// it; FINALLYSHELL_TEST_AICLI_ONLY picks tools ("claude,codex").
func TestDesktopAICLILive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_AICLI") != "1" {
		t.Skip("FINALLYSHELL_TEST_AICLI=1 not set: it uses the tools' subscriptions")
	}
	only := os.Getenv("FINALLYSHELL_TEST_AICLI_ONLY")
	for _, found := range aicli.Detect(t.Context(), aicli.Known()) {
		if found.Path == "" || only != "" && !strings.Contains(","+only+",", ","+found.ID+",") {
			continue
		}
		t.Run(found.ID, func(t *testing.T) {
			a, platform, session := connectTestServer(t)
			t.Cleanup(session.disconnect)
			platform.until(t, "the connection", func() bool { return session.status == statusConnected })
			a.settings.AICLI = &config.AICLISettings{Agent: found.ID, Path: found.Path}
			a.aiCheckReady()
			t.Cleanup(a.aiCLIQuit)
			window := a.desktopOpen(session, appAI, nil)
			state := window.state.(*desktopAIState)
			a.settings.AI = &config.AISettings{NoServerProfile: true}
			platform.until(t, "the conversations read", func() bool { return a.ai.loaded && !a.ai.loading })
			state.draft = "Run `cat /etc/os-release` on the server with run_command, then tell me its PRETTY_NAME in one line."
			a.desktopAISend(window, state)
			// A real tool takes its time: up to three minutes, a command
			// that waits allowed as the user would.
			deadline := time.After(3 * time.Minute)
			for state.run != nil || state.cancel != nil {
				select {
				case fn := <-platform.posts:
					fn()
				case <-time.After(50 * time.Millisecond):
				case <-deadline:
					t.Fatalf("no answer in three minutes: %q", state.status)
				}
				if run := state.run; run != nil {
					for _, card := range run.cards {
						if card.Status == aiCmdWaiting {
							card.confirm = "RUN"
							a.aiAnswer(state, card, true)
						}
					}
				}
			}
			if state.chat == nil {
				t.Fatalf("nothing was asked: status %q, loading %v, locked %v", state.status, a.ai.loading, a.Locked())
			}
			var ran, reply []string
			for _, m := range state.chat.Messages {
				switch m.Role {
				case "command":
					ran = append(ran, m.Text+" → "+strings.TrimSpace(firstLine(m.output)))
				case "assistant":
					reply = append(reply, m.Text)
				}
			}
			t.Logf("%s %s: status %q\nran %q\nreply %q", found.Name, found.Version, state.status, ran, strings.Join(reply, " | "))
			if state.failed || len(ran) == 0 || !strings.Contains(strings.Join(ran, "\n"), "os-release") {
				t.Fatalf("the tool did not run the command on the server")
			}
			if !strings.Contains(strings.ToLower(strings.Join(reply, " ")), "debian") {
				t.Fatalf("the reply does not name the server's system")
			}
		})
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
