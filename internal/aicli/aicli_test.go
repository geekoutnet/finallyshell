package aicli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeOptions start the test binary as the fake tool of kind.
func fakeOptions(t *testing.T, fake string, kind Kind) Options {
	t.Helper()
	t.Setenv(fakeEnv, fake)
	t.Setenv(fakeRecord, filepath.Join(t.TempDir(), "record.json"))
	id := fake
	if kind == KindACP {
		id = "agy"
	}
	return Options{
		Agent:        Agent{ID: id, Name: "Fake " + fake, Kind: kind, Command: os.Args[0]},
		Path:         os.Args[0],
		Dir:          t.TempDir(),
		SystemPrompt: "SYSTEM PROMPT",
		MCP:          MCPServer{Name: "srv", Command: "bridge", Args: []string{"--mcp-bridge", "127.0.0.1:1"}, Env: map[string]string{"TOKEN": "secret"}},
	}
}

func recorded(t *testing.T, v any) {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(fakeRecord))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// turn is what a turn told, by kind.
type turn struct {
	text, thinking string
	calls, refused []string
}

func prompt(t *testing.T, s Session, text string) (turn, error) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	var got turn
	err := s.Prompt(ctx, text, nil, func(ev Event) {
		switch ev.Kind {
		case EventText:
			got.text += ev.Text
		case EventThinking:
			got.thinking += ev.Text
		case EventToolCall:
			got.calls = append(got.calls, ev.Text)
		case EventRefused:
			got.refused = append(got.refused, ev.Text)
		}
	})
	return got, err
}

// cancelMidTurn cancels a slow turn once its first text came, and checks
// that Prompt returns at once with the cancellation.
func cancelMidTurn(t *testing.T, s Session) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	err := s.Prompt(ctx, "slow", nil, func(ev Event) {
		if ev.Kind == EventText {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled turn: %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("cancelling took %v", d)
	}
}

func closeTwice(t *testing.T, s Session) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
}

// noLeaks checks that the goroutines a test started have ended.
func noLeaks(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if n := runtime.NumGoroutine(); n > before {
			buf := make([]byte, 1<<16)
			t.Errorf("%d goroutines left over:\n%s", n-before, buf[:runtime.Stack(buf, true)])
		}
	})
}

func TestClaude(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "claude", KindClaude)
	opt.Model = "sonnet"
	s, err := Start(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTwice(t, s)

	var args []string
	recorded(t, &args)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-p --input-format stream-json --output-format stream-json", "--tools  --strict-mcp-config",
		"--permission-mode dontAsk", "--allowedTools mcp__srv__*", "--model sonnet", "--setting-sources user"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q lack %q", joined, want)
		}
	}
	i := slices.Index(args, "--tools")
	if i < 0 || args[i+1] != "" {
		t.Errorf("--tools is not empty: %q", args)
	}
	mcpFile := args[slices.Index(args, "--mcp-config")+1]
	var cfg struct {
		MCPServers map[string]struct {
			Type, Command string
			Args          []string
			Env           map[string]string
		} `json:"mcpServers"`
	}
	data, _ := os.ReadFile(mcpFile)
	json.Unmarshal(data, &cfg)
	if srv := cfg.MCPServers["srv"]; srv.Type != "stdio" || srv.Command != "bridge" || len(srv.Args) != 2 || srv.Env["TOKEN"] != "secret" {
		t.Errorf("MCP config %s", data)
	}
	promptFile := args[slices.Index(args, "--append-system-prompt-file")+1]
	if data, _ := os.ReadFile(promptFile); string(data) != "SYSTEM PROMPT" {
		t.Errorf("system prompt file has %q", data)
	}

	if got, want := s.Models(), []Model{{"default", "Default (recommended)"}, {"opus", "Opus"}, {"haiku", "Haiku"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Models() = %v, want %v", got, want)
	}
	if s.Model() != "sonnet" {
		t.Errorf("Model() = %q", s.Model())
	}

	got, err := prompt(t, s, "hello")
	if err != nil {
		t.Fatal(err)
	}
	want := turn{text: "Hello world\n\non sonnet", thinking: "Let me think", calls: []string{"run_command"}, refused: []string{"Bash"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("turn = %+v, want %+v", got, want)
	}

	if err := s.SetModel(context.Background(), "haiku"); err != nil {
		t.Fatal(err)
	}
	cancelMidTurn(t, s)
	got, err = prompt(t, s, "hello")
	if err != nil || !strings.HasSuffix(got.text, "on haiku") {
		t.Errorf("after the switch and the cancel: %q, %v", got.text, err)
	}

	_, err = prompt(t, s, "auth")
	if !errors.Is(err, ErrNotLoggedIn) || !strings.Contains(err.Error(), "claude") {
		t.Errorf("logged out turn: %v", err)
	}

	_, err = prompt(t, s, "crash")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("crashed turn: %v", err)
	}

	closeTwice(t, s)
	if _, err := os.Stat(mcpFile); !os.IsNotExist(err) {
		t.Errorf("the MCP config is left: %v", err)
	}
}

func TestClaudeNotLoggedIn(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "claude", KindClaude)
	t.Setenv(fakeScenario, "notloggedin")
	_, err := Start(context.Background(), opt)
	if !errors.Is(err, ErrNotLoggedIn) || !strings.Contains(err.Error(), "run `claude`") {
		t.Fatalf("Start: %v", err)
	}
}

func TestCodex(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "codex", KindCodex)
	s, err := Start(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTwice(t, s)

	var params map[string]any
	recorded(t, &params)
	if params["developerInstructions"] != "SYSTEM PROMPT" || params["cwd"] != opt.Dir || params["sandbox"] != "read-only" ||
		params["approvalPolicy"] != "on-request" || params["approvalsReviewer"] != "user" {
		t.Errorf("thread/start params %v", params)
	}
	if _, ok := params["model"]; ok {
		t.Errorf("a default model was named: %v", params["model"])
	}
	servers := obj(path(params, "config", "mcp_servers"))
	if !reflect.DeepEqual(servers["other"], map[string]any{"enabled": false}) {
		t.Errorf("the user's MCP server is not off: %v", servers)
	}
	srv := obj(servers["srv"])
	if srv["command"] != "bridge" || path(srv, "env", "TOKEN") != "secret" || srv["enabled"] != true {
		t.Errorf("the app's MCP server is %v", srv)
	}
	if path(params, "config", "features", "shell_tool") != false || path(params, "config", "web_search") != "disabled" {
		t.Errorf("config %v", path(params, "config"))
	}

	if got, want := s.Models(), []Model{{"m1", "Model One"}, {"m2", ""}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Models() = %v, want %v", got, want)
	}

	if err := s.SetModel(context.Background(), "m2"); err != nil {
		t.Fatal(err)
	}
	got, err := prompt(t, s, "hello")
	if err != nil {
		t.Fatal(err)
	}
	want := turn{text: "Hello world\n\non m2\n\nDone", thinking: "Thinking", calls: []string{"run_command", "shell"}, refused: []string{"shell", "other.x"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("turn = %+v, want %+v", got, want)
	}
	if s.Model() != "m2" {
		t.Errorf("Model() = %q", s.Model())
	}

	cancelMidTurn(t, s)
	if got, err := prompt(t, s, "hello"); err != nil || !strings.HasPrefix(got.text, "Hello world") {
		t.Errorf("after the cancel: %q, %v", got.text, err)
	}

	_, err = prompt(t, s, "auth")
	if !errors.Is(err, ErrNotLoggedIn) || !strings.Contains(err.Error(), "codex login") {
		t.Errorf("logged out turn: %v", err)
	}

	_, err = prompt(t, s, "crash")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("crashed turn: %v", err)
	}
}

func TestCodexNotLoggedIn(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "codex", KindCodex)
	t.Setenv(fakeScenario, "notloggedin")
	_, err := Start(context.Background(), opt)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("Start: %v", err)
	}
}

func TestACP(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "acp", KindACP)
	s, err := Start(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTwice(t, s)

	if got, want := s.Models(), []Model{{"g-high", "G (High)"}, {"g-low", "G (Low)"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Models() = %v, want %v", got, want)
	}
	if err := s.SetModel(context.Background(), "g-low"); err != nil {
		t.Fatal(err)
	}
	got, err := prompt(t, s, "hello")
	if err != nil {
		t.Fatal(err)
	}
	want := turn{text: "Hello \n\nworld on g-low", thinking: "Hmm", calls: []string{"run_command", "ls"}, refused: []string{"ls", "srv_run; rm -rf ~", "fs/read_text_file"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("turn = %+v, want %+v", got, want)
	}

	var given []any
	recorded(t, &given)
	newParams := obj(given[0])
	if path(newParams, "_meta", "antigravity", "systemPrompt", "append") != "SYSTEM PROMPT" || newParams["cwd"] != opt.Dir {
		t.Errorf("session/new params %v", newParams)
	}
	servers, _ := newParams["mcpServers"].([]any)
	if len(servers) != 1 || path(servers[0], "name") != "srv" || path(servers[0], "command") != "bridge" ||
		!reflect.DeepEqual(path(servers[0], "env"), []any{map[string]any{"name": "TOKEN", "value": "secret"}}) {
		t.Errorf("mcpServers %v", servers)
	}
	if given[2] != "hello" {
		t.Errorf("the prompt went as %q", given[2])
	}

	cancelMidTurn(t, s)
	if got, err := prompt(t, s, "hello"); err != nil || !strings.HasPrefix(got.text, "Hello") {
		t.Errorf("after the cancel: %q, %v", got.text, err)
	}

	_, err = prompt(t, s, "crash")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("crashed turn: %v", err)
	}
}

// TestACPConfigModels is an OpenCode-like agent: models as a config
// option, no way to take a system prompt but its own config.
func TestACPConfigModels(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "acp", KindACP)
	t.Setenv(fakeScenario, "config")
	for _, id := range []string{"opencode", "custom"} {
		t.Run(id, func(t *testing.T) {
			opt.Agent.ID = id
			opt.Model = "p/b"
			s, err := Start(context.Background(), opt)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got, want := s.Models(), []Model{{"p/a", "Model A"}, {"p/b", ""}}; !reflect.DeepEqual(got, want) {
				t.Errorf("Models() = %v, want %v", got, want)
			}
			got, err := prompt(t, s, "hello")
			if err != nil || !strings.HasSuffix(got.text, "world on p/b") {
				t.Errorf("turn: %q, %v", got.text, err)
			}
			var given []any
			recorded(t, &given)
			cfg, text := str(given[1]), str(given[2])
			if id == "opencode" {
				if !strings.Contains(cfg, `"*":"deny"`) || !strings.HasSuffix(strings.SplitN(cfg, `"instructions"`, 2)[0], `"srv_*":"allow"},`) ||
					!strings.Contains(cfg, acpPromptFile) || text != "hello" {
					t.Errorf("OpenCode's config %s, prompt %q", cfg, text)
				}
			} else if cfg != "" || !strings.HasPrefix(text, "<system-instructions>\nSYSTEM PROMPT\n</system-instructions>") {
				t.Errorf("config %q, prompt %q", cfg, text)
			}
		})
	}
}

func TestACPNotLoggedIn(t *testing.T) {
	noLeaks(t)
	opt := fakeOptions(t, "acp", KindACP)
	t.Setenv(fakeScenario, "notloggedin")
	_, err := Start(context.Background(), opt)
	if !errors.Is(err, ErrNotLoggedIn) || !strings.Contains(err.Error(), "run `agy`") {
		t.Fatalf("Start: %v", err)
	}
}

// TestCloseKillsTree checks that Close ends what the tool started too.
func TestCloseKillsTree(t *testing.T) {
	opt := fakeOptions(t, "claude", KindClaude)
	t.Setenv(fakeScenario, "tree")
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv(fakeChildPID, pidFile)
	s, err := Start(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(data))
	}
	if pid == 0 {
		s.Close()
		t.Fatal("the fake's child did not start")
	}
	s.Close()
	if !processGone(pid, 5*time.Second) {
		t.Errorf("the tool's child %d outlived Close", pid)
	}
}

// processGone says whether the process pid ends within d.
func processGone(pid int, d time.Duration) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	if runtime.GOOS == "windows" {
		// Wait works for any process on Windows.
		done := make(chan struct{})
		go func() {
			p.Wait()
			close(done)
		}()
		select {
		case <-done:
			return true
		case <-time.After(d):
			p.Kill()
			return false
		}
	}
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if p.Signal(syscall.Signal(0)) != nil {
			return true
		}
	}
	p.Kill()
	return false
}

func TestListModels(t *testing.T) {
	noLeaks(t)
	for _, c := range []struct {
		fake string
		kind Kind
		want []Model
	}{
		{"claude", KindClaude, []Model{{"default", "Default (recommended)"}, {"opus", "Opus"}, {"haiku", "Haiku"}}},
		{"codex", KindCodex, []Model{{"m1", "Model One"}, {"m2", ""}}},
		{"acp", KindACP, []Model{{"g-high", "G (High)"}, {"g-low", "G (Low)"}}},
	} {
		t.Run(c.fake, func(t *testing.T) {
			opt := fakeOptions(t, c.fake, c.kind)
			models, err := ListModels(context.Background(), Found{Agent: opt.Agent, Path: opt.Path})
			if err != nil || !reflect.DeepEqual(models, c.want) {
				t.Errorf("ListModels = %v, %v, want %v", models, err, c.want)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	t.Setenv(fakeEnv, "version")
	found := Detect(context.Background(), []Agent{
		{ID: "fake", Command: os.Args[0]},
		{ID: "none", Command: "finallyshell-no-such-tool"},
	})
	if found[0].Path == "" || found[0].Version != "fake-tool 1.2.3" || found[0].Err != nil {
		t.Errorf("found %+v", found[0])
	}
	if found[1].Path != "" || found[1].ID != "none" {
		t.Errorf("found %+v", found[1])
	}
}

// A GUI app's PATH lacks where the tools' installers put them (on macOS
// /usr/bin:/bin:/usr/sbin:/sbin): a tool with no program path set starts,
// and lists its models, from where Detect finds it.
func TestStartFindsToolOffPATH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	name := "finallyshell-fake-claude"
	tool := filepath.Join(home, ".local", "bin", name)
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	exe, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool, exe, 0o755); err != nil {
		t.Fatal(err)
	}
	opt := fakeOptions(t, "claude", KindClaude)
	opt.Agent.Command, opt.Path = name, ""
	s, err := Start(context.Background(), opt)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	s.Close()
	if models, err := ListModels(context.Background(), Found{Agent: opt.Agent}); err != nil || len(models) == 0 {
		t.Errorf("ListModels = %v, %v", models, err)
	}
}

func TestResolveProgram(t *testing.T) {
	if runtime.GOOS != "windows" {
		if prog, args := resolveProgram("/usr/bin/claude"); prog != "/usr/bin/claude" || args != nil {
			t.Errorf("resolveProgram = %q %q", prog, args)
		}
		return
	}
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exe := write(`node_modules\@anthropic-ai\claude-code\bin\claude.exe`, "")
	script := write(`node_modules\@openai\codex\bin\codex.js`, "")
	node := write("node.exe", "")
	claude := write("claude.cmd", "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n"+
		`"%dp0%\node_modules\@anthropic-ai\claude-code\bin\claude.exe"   %*`+"\r\n")
	codex := write("codex.cmd", "@ECHO off\r\nCALL :find_dp0\r\n"+`IF EXIST "%dp0%\node.exe" (`+"\r\n"+`  SET "_prog=%dp0%\node.exe"`+"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n)\r\n"+
		`endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\node_modules\@openai\codex\bin\codex.js" %*`+"\r\n")
	other := write("other.cmd", "@echo off\r\necho hi\r\n")
	if prog, args := resolveProgram(claude); !strings.EqualFold(prog, exe) || args != nil {
		t.Errorf("claude.cmd runs %q %q", prog, args)
	}
	if prog, args := resolveProgram(codex); !strings.EqualFold(prog, node) || len(args) != 1 || !strings.EqualFold(args[0], script) {
		t.Errorf("codex.cmd runs %q %q", prog, args)
	}
	if prog, args := resolveProgram(other); prog != other || args != nil {
		t.Errorf("other.cmd runs %q %q", prog, args)
	}
}

func TestMCPToolName(t *testing.T) {
	for _, c := range []struct {
		name, bare string
		ours       bool
	}{
		{"mcp__srv__run_command", "run_command", true},
		{"srv_run_command", "run_command", true},
		{"srv.run_command", "run_command", true},
		{"Bash", "Bash", false},
		{"srv", "srv", false},
		{"mcp__other__x", "mcp__other__x", false},
	} {
		if bare, ours := mcpToolName("srv", c.name); bare != c.bare || ours != c.ours {
			t.Errorf("mcpToolName(%q) = %q, %v", c.name, bare, ours)
		}
	}
}
