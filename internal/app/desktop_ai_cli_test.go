package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"finallyshell/internal/aicli"
	"finallyshell/internal/aicli/mcp"
	"finallyshell/internal/config"
	"finallyshell/locales"
)

// fakeCLI is a command-line tool's session as the tests play it: its turns
// call the app's run_command over the real MCP server, as a tool does.
type fakeCLI struct {
	opt     aicli.Options
	turn    func(f *fakeCLI, ctx context.Context, text string, event func(aicli.Event)) error
	model   string
	mu      sync.Mutex
	prompts []string
	results []string
	closed  bool
	conn    net.Conn
	reader  *bufio.Reader
	id      int
}

func (f *fakeCLI) Models() []aicli.Model { return []aicli.Model{{ID: "fast"}, {ID: "smart"}} }
func (f *fakeCLI) Model() string         { return f.model }
func (f *fakeCLI) SetModel(_ context.Context, id string) error {
	f.model = id
	return nil
}
func (f *fakeCLI) Prompt(ctx context.Context, text string, event func(aicli.Event)) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	f.mu.Unlock()
	return f.turn(f, ctx, text, event)
}
func (f *fakeCLI) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	if f.conn != nil {
		f.conn.Close()
	}
	return nil
}

// call calls the MCP server's tool as the tool would, through its bridge's
// connection: the server's address and token, from the options.
func (f *fakeCLI) call(ctx context.Context, name string, args any) (string, error) {
	if f.conn == nil {
		addr := f.opt.MCP.Args[len(f.opt.MCP.Args)-1]
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return "", err
		}
		f.conn, f.reader = conn, bufio.NewReader(conn)
		fmt.Fprintln(conn, f.opt.MCP.Env[mcp.TokenEnv])
		if _, err := f.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "fake"}}); err != nil {
			return "", err
		}
		fmt.Fprintln(conn, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	}
	stop := context.AfterFunc(ctx, func() { f.conn.Close() })
	defer stop()
	raw, err := f.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var result struct {
		Content []struct{ Text string } `json:"content"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Content) == 0 {
		return "", fmt.Errorf("bad result %s", raw)
	}
	f.mu.Lock()
	f.results = append(f.results, result.Content[0].Text)
	f.mu.Unlock()
	return result.Content[0].Text, nil
}

func (f *fakeCLI) rpc(method string, params any) (json.RawMessage, error) {
	f.id++
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": f.id, "method": method, "params": params})
	if _, err := f.conn.Write(append(req, '\n')); err != nil {
		return nil, err
	}
	for {
		line, err := f.reader.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var resp struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct{ Message string }
		}
		if json.Unmarshal(line, &resp) == nil && resp.ID == f.id {
			if resp.Error != nil {
				return nil, errors.New(resp.Error.Message)
			}
			return resp.Result, nil
		}
	}
}

// aiCLITest is an assistant using a fake tool, on a desktop whose server
// runs commands as runAICommand's fake.
type aiCLITest struct {
	*aiAgentTest
	starts []aicli.Options
	fakes  []*fakeCLI
}

func newAICLITest(t *testing.T, turn func(f *fakeCLI, ctx context.Context, text string, event func(aicli.Event)) error, startErr error) *aiCLITest {
	t.Helper()
	at := newAIAgentTest(t, func(string) string { t.Error("the API was asked in the tool's mode"); return "" })
	ct := &aiCLITest{aiAgentTest: at}
	start := aicliStart
	aicliStart = func(_ context.Context, opt aicli.Options) (aicli.Session, error) {
		at.mu.Lock()
		defer at.mu.Unlock()
		ct.starts = append(ct.starts, opt)
		if startErr != nil {
			return nil, startErr
		}
		f := &fakeCLI{opt: opt, turn: turn, model: opt.Model}
		ct.fakes = append(ct.fakes, f)
		return f, nil
	}
	t.Cleanup(func() { aicliStart = start })
	list := aicliListModels
	aicliListModels = func(context.Context, aicli.Found) ([]aicli.Model, error) {
		return []aicli.Model{{ID: "fast"}, {ID: "smart", Name: "Smart"}}, nil
	}
	t.Cleanup(func() { aicliListModels = list })
	at.a.settings.AICLI = &config.AICLISettings{Agent: "claude"}
	at.a.aiCheckReady()
	t.Cleanup(at.a.aiCLICloseAll)
	return ct
}

func (ct *aiCLITest) fake(i int) *fakeCLI {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if i >= len(ct.fakes) {
		return nil
	}
	return ct.fakes[i]
}

// TestDesktopAICLIRunsCommands has a tool run a read-only command at once
// and a restart once the user allows it, over MCP, as the API's model
// does, the results going back to the tool and its text to the chat.
func TestDesktopAICLIRunsCommands(t *testing.T) {
	ct := newAICLITest(t, func(f *fakeCLI, ctx context.Context, _ string, event func(aicli.Event)) error {
		event(aicli.Event{Kind: aicli.EventText, Text: "Checking the disk. "})
		out, err := f.call(ctx, "run_command", map[string]any{"command": "df -h", "reason": "see the disk"})
		if err != nil {
			return err
		}
		if !strings.Contains(out, "/dev/vda1") {
			return fmt.Errorf("the tool got %q", out)
		}
		event(aicli.Event{Kind: aicli.EventText, Text: "Restarting nginx."})
		if _, err := f.call(ctx, "run_command", map[string]any{"command": "systemctl restart nginx", "reason": "reload"}); err != nil {
			return err
		}
		event(aicli.Event{Kind: aicli.EventText, Text: "Done."})
		return nil
	}, nil)
	ct.ask("free up the disk")
	ct.platform.until(t, "the restart waiting", func() bool {
		cards := ct.cards()
		return len(cards) == 2 && cards[1].Status == aiCmdWaiting
	})
	if ran := ct.ran(); !slices.Equal(ran, []string{"df -h"}) {
		t.Fatalf("ran %q before the user allowed the restart", ran)
	}
	ct.a.aiAnswer(ct.state, ct.cards()[1], true)
	ct.platform.until(t, "the turn's end", func() bool { return ct.state.run == nil })
	if ct.state.failed {
		t.Fatalf("failed: %s", ct.state.status)
	}
	if ran := ct.ran(); !slices.Equal(ran, []string{"df -h", "systemctl restart nginx"}) {
		t.Fatalf("ran %q", ran)
	}
	// The chat: the reply, the card, the reply, the card, the reply.
	var roles []string
	for _, m := range ct.state.chat.Messages {
		roles = append(roles, m.Role+":"+m.Text)
	}
	want := []string{"user:free up the disk", "assistant:Checking the disk. ", "command:df -h", "assistant:Restarting nginx.", "command:systemctl restart nginx", "assistant:Done."}
	if !slices.Equal(roles, want) {
		t.Fatalf("chat %q", roles)
	}
	// The tool started in a folder of its own, with the server's MCP and
	// the app's instructions.
	opt := ct.starts[0]
	if opt.Agent.ID != "claude" || opt.Dir == "" || opt.MCP.Name != "finallyshell" || !strings.Contains(opt.SystemPrompt, aiCLIToolNote) ||
		!strings.Contains(opt.SystemPrompt, "Debian") {
		t.Fatalf("started with %+v", opt)
	}
	// A second question goes to the same tool, which keeps the
	// conversation: no history sent again.
	f := ct.fake(0)
	f.turn = func(_ *fakeCLI, _ context.Context, _ string, event func(aicli.Event)) error {
		event(aicli.Event{Kind: aicli.EventText, Text: "Again."})
		return nil
	}
	ct.ask("and now?")
	ct.platform.until(t, "the second turn", func() bool { return ct.state.run == nil })
	if len(ct.starts) != 1 || len(f.prompts) != 2 || strings.Contains(f.prompts[1], "[The conversation so far]") {
		t.Fatalf("starts %d, prompts %q", len(ct.starts), f.prompts)
	}
}

// TestDesktopAICLIRefusedAndStopped: a command the user refuses tells the
// tool so; stopping the question ends the tool's turn and its call.
func TestDesktopAICLIRefusedAndStopped(t *testing.T) {
	stopped := make(chan error, 1)
	ct := newAICLITest(t, func(f *fakeCLI, ctx context.Context, text string, event func(aicli.Event)) error {
		out, err := f.call(ctx, "run_command", map[string]any{"command": "rm -rf /tmp/cache"})
		if text == "refuse" {
			if err != nil || !strings.Contains(out, "refused") {
				return fmt.Errorf("the tool got %q, %v", out, err)
			}
			event(aicli.Event{Kind: aicli.EventText, Text: "OK, I will not."})
			return nil
		}
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}, nil)
	ct.ask("refuse")
	ct.platform.until(t, "the command waiting", func() bool { cards := ct.cards(); return len(cards) == 1 && cards[0].Status == aiCmdWaiting })
	ct.a.aiAnswer(ct.state, ct.cards()[0], false)
	ct.platform.until(t, "the turn's end", func() bool { return ct.state.run == nil })
	if ct.state.failed || len(ct.ran()) != 0 {
		t.Fatalf("failed %v (%s), ran %q", ct.state.failed, ct.state.status, ct.ran())
	}
	ct.ask("stop")
	ct.platform.until(t, "the second command waiting", func() bool { cards := ct.cards(); return len(cards) == 2 && cards[1].Status == aiCmdWaiting })
	ct.a.desktopAIStop(ct.state)
	if err := <-stopped; err == nil {
		t.Fatal("the tool's turn was not stopped")
	}
	if len(ct.ran()) != 0 {
		t.Fatalf("ran %q", ct.ran())
	}
}

// TestDesktopAICLINotLoggedIn says how to log in when the tool needs it.
func TestDesktopAICLINotLoggedIn(t *testing.T) {
	ct := newAICLITest(t, nil, fmt.Errorf("%w: run claude once in a terminal", aicli.ErrNotLoggedIn))
	ct.ask("hello")
	ct.platform.until(t, "the error", func() bool { return ct.state.run == nil && ct.state.failed })
	if !strings.Contains(ct.state.status, locales.AiCLINotLoggedIn()) || !strings.Contains(ct.state.status, "run claude once") {
		t.Fatalf("status %q", ct.state.status)
	}
	if ct.a.ai.cli[ct.state.chat] != nil {
		t.Fatal("a tool that failed to start is kept")
	}
}

// TestDesktopAICLIHistoryAndModel: a conversation going on with a tool
// that just started gets the conversation so far once; the model chosen
// in the window goes to the tool.
func TestDesktopAICLIHistoryAndModel(t *testing.T) {
	ct := newAICLITest(t, func(_ *fakeCLI, _ context.Context, _ string, event func(aicli.Event)) error {
		event(aicli.Event{Kind: aicli.EventText, Text: "Sure."})
		return nil
	}, nil)
	ct.state.chat = &desktopAIChat{Host: aiHost(ct.session), Messages: []*desktopAIMessage{
		{Role: "user", Text: "what OS is it?"}, {Role: "assistant", Text: "Debian 12."}}}
	ct.state.model, ct.state.useHistory = "smart", true // as choosing the conversation does
	ct.ask("and its kernel?")
	ct.platform.until(t, "the reply", func() bool { return ct.state.run == nil })
	f := ct.fake(0)
	if f == nil || len(f.prompts) != 1 || !strings.Contains(f.prompts[0], "Debian 12.") || !strings.Contains(f.prompts[0], "and its kernel?") {
		t.Fatalf("prompts %q", f.prompts)
	}
	if f.model != "smart" {
		t.Fatalf("model %q", f.model)
	}
	// Settings changed: the tool starts again with them.
	ct.a.aiCLICloseAll()
	ct.platform.until(t, "the tool closed", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.closed })
	if _, err := os.Stat(ct.starts[0].Dir); !os.IsNotExist(err) {
		t.Fatalf("its folder is left: %v", err)
	}
}

// TestAICLISettingsStayOnThisDevice: the tool's choice is a local
// setting, which sync neither sends nor replaces.
func TestAICLISettingsStayOnThisDevice(t *testing.T) {
	s := config.Settings{AICLI: &config.AICLISettings{Agent: "codex", Model: "o9"}, AI: &config.AISettings{SystemPrompt: "be brief"}}
	synced := config.SyncedSettings(s)
	if _, ok := synced["aiCli"]; ok {
		t.Fatal("the tool's choice is synced")
	}
	if _, ok := synced["ai"]; !ok {
		t.Fatal("the shared AI settings are not synced")
	}
	got := config.WithSyncedSettings(s, synced)
	if got.AICLI == nil || got.AICLI.Agent != "codex" {
		t.Fatalf("sync lost the tool: %+v", got.AICLI)
	}
}

// TestAICLICommandGenerator has the terminal's generator ask the tool, with
// no tools, for one command.
func TestAICLICommandGenerator(t *testing.T) {
	ct := newAICLITest(t, func(_ *fakeCLI, _ context.Context, text string, event func(aicli.Event)) error {
		event(aicli.Event{Kind: aicli.EventText, Text: "```sh\ndf -h /\n```"})
		return nil
	}, nil)
	text, err := aiCLIOneShot(t.Context(), aicli.Agent{ID: "claude", Kind: aicli.KindClaude, Command: "claude"}, "", "fast", "be terse", "disk usage")
	if err != nil || !strings.Contains(text, "df -h /") {
		t.Fatalf("got %q, %v", text, err)
	}
	opt := ct.starts[len(ct.starts)-1]
	if opt.SystemPrompt != "be terse" || opt.Model != "fast" {
		t.Fatalf("started with %+v", opt)
	}
	if f := ct.fake(len(ct.fakes) - 1); !f.closed {
		t.Fatal("the one-shot tool was not closed")
	}
}
