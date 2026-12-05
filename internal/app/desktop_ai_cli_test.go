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

	"finallyshell/internal/ai"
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
	images  [][]ai.Image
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
func (f *fakeCLI) Prompt(ctx context.Context, text string, images []ai.Image, event func(aicli.Event)) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	f.images = append(f.images, images)
	f.mu.Unlock()
	return f.turn(f, ctx, text, event)
}

// promptCount is how many prompts the tool got, read while it may get more.
func (f *fakeCLI) promptCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

func (f *fakeCLI) Close() error {
	f.mu.Lock()
	f.closed = true
	conn := f.conn
	f.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	return nil
}

// call calls the MCP server's tool as the tool would, through its bridge's
// connection: the server's address and token, from the options.
func (f *fakeCLI) call(ctx context.Context, name string, args any) (string, error) {
	f.mu.Lock()
	conn, closed := f.conn, f.closed
	f.mu.Unlock()
	if closed {
		return "", net.ErrClosed // as a tool closed has no MCP server left
	}
	if conn == nil {
		addr := f.opt.MCP.Args[len(f.opt.MCP.Args)-1]
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return "", err
		}
		f.mu.Lock()
		f.conn, f.reader = conn, bufio.NewReader(conn)
		f.mu.Unlock()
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
	ct.platform.until(t, "the second turn", func() bool { return ct.state.cancel == nil }) // set from the question until its end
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
	ct.platform.until(t, "the reply", func() bool { return ct.state.cancel == nil }) // set from the question until its end
	f := ct.fake(0)
	if f == nil {
		t.Fatalf("no tool started; status %q", ct.state.status)
	}
	if len(f.prompts) != 1 || !strings.Contains(f.prompts[0], "Debian 12.") || !strings.Contains(f.prompts[0], "and its kernel?") {
		t.Fatalf("prompts %q", f.prompts)
	}
	if f.model != "smart" {
		t.Fatalf("model %q", f.model)
	}
	// Settings changed: the tool starts again with them.
	ct.a.aiCLICloseAll()
	ct.platform.until(t, "the tool closed", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.closed })
	// Its folder goes last, after the tool and the MCP server.
	ct.platform.until(t, "its folder removed", func() bool { _, err := os.Stat(ct.starts[0].Dir); return os.IsNotExist(err) })
}

// TestAICLISettingsStayOnDevice: the shared AI settings sync; the tool
// this device uses does not, and stays whatever comes.
func TestAICLISettingsStayOnDevice(t *testing.T) {
	s := config.Settings{AICLI: &config.AICLISettings{Agent: "codex", Path: "/opt/codex", Model: "o9"}, AI: &config.AISettings{SystemPrompt: "be brief"}}
	synced := config.SyncedSettings(s)
	if v, ok := synced["aiCli"]; ok {
		t.Fatalf("the tool is synced: %s", v)
	}
	if _, ok := synced["ai"]; !ok {
		t.Fatal("the shared AI settings are not synced")
	}
	got := config.WithSyncedSettings(s, synced)
	if got.AICLI == nil || got.AICLI.Agent != "codex" || got.AICLI.Path != "/opt/codex" || got.AICLI.Model != "o9" {
		t.Fatalf("sync lost this device's tool: %+v", got.AICLI)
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

// TestAICLIOptionsPage chooses a tool found on this computer on the AI
// page, lists its models and keeps it, on this device.
func TestAICLIOptionsPage(t *testing.T) {
	a, platform, _, _ := desktopTestApp(t)
	detect, list := aicliDetect, aicliListModels
	t.Cleanup(func() { aicliDetect, aicliListModels = detect, list })
	aicliDetect = func(_ context.Context, agents []aicli.Agent) []aicli.Found {
		var out []aicli.Found
		for _, agent := range agents {
			found := aicli.Found{Agent: agent}
			switch agent.ID {
			case "claude":
				found.Path, found.Version = "/usr/local/bin/claude", "2.1.332 (Claude Code)"
			case "codex":
				found.Path, found.Version = "/usr/local/bin/codex", "codex-cli 0.172.0"
			case "agy":
				found.Path, found.Version = "/usr/local/bin/agy", "1.5.11"
			}
			out = append(out, found)
		}
		return out
	}
	aicliListModels = func(_ context.Context, found aicli.Found) ([]aicli.Model, error) {
		if found.ID != "agy" || found.Path != "/usr/local/bin/agy" {
			return nil, fmt.Errorf("listed %+v", found)
		}
		return []aicli.Model{{ID: "gemini-4-hydrogen-high", Name: "Gemini 4 Hydrogen (High)"}, {ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"}}, nil
	}
	a.settings.AI = &config.AISettings{SystemPrompt: "be brief"}
	a.openAIOptions()
	options := platform.show(t, WindowOptions)
	options.SetSize(820, 1200) // the page whole, Save in view
	state := a.ai.options
	if state.cli.mode != aiCLIModeAPI {
		t.Fatalf("mode %q", state.cli.mode)
	}
	state.cli.mode = "agy"
	options.Frame()
	platform.until(t, "the tools found", func() bool { options.Frame(); return state.cli.detected })
	options.Frame()
	if !options.HasText(locales.AiCLIIntro()) {
		t.Fatal("no tool's fields")
	}
	aiTestClick(t, options, locales.AiFetchModels())
	platform.until(t, "the models", func() bool { return state.cancel == nil })
	if len(state.cli.models) != 2 || state.failed {
		t.Fatalf("models %+v, status %q", state.cli.models, state.status)
	}
	state.cli.model = "claude-sonnet-4-6"
	options.Frame()
	saveShot(t, options, "ai-cli-options.png")
	aiTestClick(t, options, locales.AiSave())
	if s := a.settings.AICLI; s == nil || s.Agent != "agy" || s.Model != "claude-sonnet-4-6" {
		t.Fatalf("kept %+v", s)
	}
	if a.settings.AI == nil || a.settings.AI.SystemPrompt != "be brief" {
		t.Fatalf("the shared settings: %+v", a.settings.AI)
	}
	if loaded := config.LoadSettings(); loaded.AICLI == nil || loaded.AICLI.Agent != "agy" {
		t.Fatalf("not saved: %+v", loaded.AICLI)
	}
	// Back to the API: the tool's choice goes.
	if !a.ai.ready {
		t.Fatal("the assistant is not ready with a tool")
	}
	state.cli.mode = aiCLIModeAPI
	options.Frame()
	if !options.HasText(locales.AiProviderAdd()) || !options.HasText(locales.AiProvidersEmpty()) {
		t.Fatal("the API's fields are not back")
	}
}

// TestDesktopAICLIParallelChats has two conversations answer at once, each
// with its own tool: each one's commands, replies and prompts stay its own.
func TestDesktopAICLIParallelChats(t *testing.T) {
	release := map[string]chan struct{}{"alpha": make(chan struct{}), "beta": make(chan struct{})}
	ct := newAICLITest(t, func(f *fakeCLI, ctx context.Context, text string, event func(aicli.Event)) error {
		name := "alpha"
		if strings.Contains(text, "beta") {
			name = "beta"
		}
		event(aicli.Event{Kind: aicli.EventText, Text: "working on " + name + ". "})
		select {
		case <-release[name]:
		case <-ctx.Done():
			return ctx.Err()
		}
		if _, err := f.call(ctx, "run_command", map[string]any{"command": "echo " + name}); err != nil {
			return err
		}
		event(aicli.Event{Kind: aicli.EventText, Text: "answer " + name})
		return nil
	}, nil)
	first := ct.state
	ct.ask("question alpha")
	ct.platform.until(t, "alpha's tool", func() bool { return ct.fake(0) != nil })
	ct.a.desktopAIOpenChat(ct.window, nil)
	second := ct.window.state.(*desktopAIState)
	if second == first {
		t.Fatal("the new conversation is the busy one")
	}
	ct.state = second
	ct.ask("question beta")
	ct.platform.until(t, "beta's tool", func() bool { return ct.fake(1) != nil })
	// The second answers first, while the first still works.
	close(release["beta"])
	ct.platform.until(t, "beta's answer", func() bool { return second.cancel == nil })
	if first.cancel == nil {
		t.Fatal("the first conversation stopped with the second")
	}
	close(release["alpha"])
	ct.platform.until(t, "alpha's answer", func() bool { return first.cancel == nil })
	text := func(st *desktopAIState) string {
		var parts []string
		for _, m := range st.chat.Messages {
			parts = append(parts, m.Role+":"+m.Text)
		}
		return strings.Join(parts, " | ")
	}
	a, b := text(first), text(second)
	if !strings.Contains(a, "command:echo alpha") || !strings.Contains(a, "answer alpha") || strings.Contains(a, "beta") {
		t.Fatalf("alpha's conversation: %s", a)
	}
	if !strings.Contains(b, "command:echo beta") || !strings.Contains(b, "answer beta") || strings.Contains(b, "alpha") {
		t.Fatalf("beta's conversation: %s", b)
	}
	fa, fb := ct.fake(0), ct.fake(1)
	if fa.opt.MCP.Args[len(fa.opt.MCP.Args)-1] == fb.opt.MCP.Args[len(fb.opt.MCP.Args)-1] {
		t.Fatal("the two conversations share an MCP server")
	}
	if len(fa.prompts) != 1 || strings.Contains(fa.prompts[0], "beta") || len(fb.prompts) != 1 || strings.Contains(fb.prompts[0], "alpha") {
		t.Fatalf("prompts %q / %q", fa.prompts, fb.prompts)
	}
	if ct.a.ai.cli[first.chat] == ct.a.ai.cli[second.chat] {
		t.Fatal("the two conversations share a tool")
	}
}

// TestDesktopAICLIStopThenAsk: a question stopped mid-turn closes the
// conversation's tool; the next one goes to a new tool, with the
// conversation so far, and nothing of the stopped turn reaches it.
func TestDesktopAICLIStopThenAsk(t *testing.T) {
	ct := newAICLITest(t, func(f *fakeCLI, ctx context.Context, text string, event func(aicli.Event)) error {
		if strings.HasPrefix(text, "slow") { // the question itself, not the history that names it
			<-ctx.Done()
			// A late call of the stopped turn, as a tool still finishing
			// it might make.
			f.call(context.Background(), "run_command", map[string]any{"command": "echo late"})
			return ctx.Err()
		}
		event(aicli.Event{Kind: aicli.EventText, Text: "fresh answer"})
		return nil
	}, nil)
	ct.ask("slow question")
	ct.platform.until(t, "the tool", func() bool { f := ct.fake(0); return f != nil && f.promptCount() == 1 })
	ct.a.desktopAIStop(ct.state)
	ct.platform.until(t, "the tool closed", func() bool { f := ct.fake(0); f.mu.Lock(); defer f.mu.Unlock(); return f.closed })
	ct.ask("next question")
	ct.platform.until(t, "the answer", func() bool { return ct.state.cancel == nil })
	if len(ct.starts) != 2 {
		t.Fatalf("%d tools started", len(ct.starts))
	}
	second := ct.fake(1)
	if len(second.prompts) != 1 || !strings.Contains(second.prompts[0], "slow question") || !strings.Contains(second.prompts[0], "next question") {
		t.Fatalf("the new tool's prompt %q", second.prompts)
	}
	for _, m := range ct.state.chat.Messages {
		if strings.Contains(m.Text, "late") {
			t.Fatalf("the stopped turn reached the conversation: %+v", m)
		}
	}
	if len(ct.ran()) != 0 {
		t.Fatalf("ran %q", ct.ran())
	}
}
