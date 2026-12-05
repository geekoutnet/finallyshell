package aicli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/ai"
)

// The Claude Code driver: one claude -p process for the session, a user
// turn a JSON line on its stdin, its stream-json lines on stdout until the
// turn's result line. Its built-in tools are off (--tools ""), only the
// MCP server's tools are allowed (--allowedTools mcp__<name>__*, which in
// -p mode with dontAsk denies all else), and control requests on stdin
// initialize it (for its models and account), switch the model and
// interrupt a turn.

// Files the driver writes into the session's folder.
const (
	claudeMCPFile    = "finallyshell-mcp.json"
	claudePromptFile = "finallyshell-system-prompt.md"
)

type claudeSession struct {
	opt   Options
	p     *proc
	files []string

	turnMu sync.Mutex // one turn or model switch at a time

	mu     sync.Mutex
	model  string
	models []Model
	nextID int
	// pending are control requests awaiting their responses.
	pending map[string]chan claudeControlResponse

	inbox    *queue[*claudeLine]
	readDone chan struct{}
	// skip counts result lines of cancelled turns still to come.
	skip int

	closeOnce sync.Once
}

// claudeLine is a line of claude's stream-json output, of any type.
type claudeLine struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	Model           string          `json:"model"`
	Event           json.RawMessage `json:"event"`
	Message         json.RawMessage `json:"message"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Error           string          `json:"error"`
	IsError         bool            `json:"is_error"`
	Result          json.RawMessage `json:"result"`
	TerminalReason  string          `json:"terminal_reason"`
	Denials         []struct {
		ToolName string `json:"tool_name"`
	} `json:"permission_denials"`
	Response  json.RawMessage `json:"response"`
	Request   json.RawMessage `json:"request"`
	RequestID string          `json:"request_id"`
}

type claudeControlResponse struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response"`
	Error     string          `json:"error"`
}

// claudeInit is what the initialize control request tells.
type claudeInit struct {
	Models []struct {
		Value       string `json:"value"`
		DisplayName string `json:"displayName"`
	} `json:"models"`
	Account struct {
		TokenSource  string `json:"tokenSource"`
		APIKeySource string `json:"apiKeySource"`
		APIProvider  string `json:"apiProvider"`
	} `json:"account"`
}

func claudeArgs(opt Options, mcpFile, promptFile string) []string {
	args := append([]string(nil), opt.Agent.Args...)
	args = append(args,
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		// None of its own tools: they would act on this computer.
		"--tools", "",
		// No MCP server but the app's, from any settings.
		"--strict-mcp-config",
		// No prompts, and none to answer: what is not allowed is denied.
		"--permission-mode", "dontAsk",
		// The user's settings only (their login and model settings), none
		// of a project's.
		"--setting-sources", "user",
		"--no-session-persistence",
	)
	if mcpFile != "" {
		args = append(args, "--mcp-config", mcpFile, "--allowedTools", "mcp__"+opt.MCP.Name+"__*")
	}
	if promptFile != "" {
		args = append(args, "--append-system-prompt-file", promptFile)
	}
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	return args
}

func startClaude(ctx context.Context, opt Options) (*claudeSession, error) {
	return startClaudeSession(ctx, opt, true)
}

// listClaudeModels starts claude for the models its initialize lists,
// its aliases when it lists none.
func listClaudeModels(ctx context.Context, found Found) ([]Model, error) {
	dir, err := os.MkdirTemp("", "finallyshell-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s, err := startClaudeSession(ctx, Options{Agent: found.Agent, Path: found.Path, Dir: dir}, false)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if models := s.Models(); len(models) > 0 {
		return models, nil
	}
	return ClaudeModels(), nil
}

func startClaudeSession(ctx context.Context, opt Options, checkLogin bool) (*claudeSession, error) {
	s := &claudeSession{
		opt:      opt,
		model:    opt.Model,
		pending:  map[string]chan claudeControlResponse{},
		inbox:    newQueue[*claudeLine](),
		readDone: make(chan struct{}),
	}
	var mcpFile, promptFile string
	if opt.MCP.Command != "" {
		cfg := map[string]any{"mcpServers": map[string]any{opt.MCP.Name: map[string]any{
			"type":    "stdio",
			"command": opt.MCP.Command,
			"args":    nonNil(opt.MCP.Args),
			"env":     nonNilMap(opt.MCP.Env),
		}}}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return nil, err
		}
		mcpFile = filepath.Join(opt.Dir, claudeMCPFile)
		// It holds the bridge's environment, its token too: the user's alone.
		if err := os.WriteFile(mcpFile, data, 0o600); err != nil {
			return nil, err
		}
		s.files = append(s.files, mcpFile)
	}
	if opt.SystemPrompt != "" {
		promptFile = filepath.Join(opt.Dir, claudePromptFile)
		if err := os.WriteFile(promptFile, []byte(opt.SystemPrompt), 0o600); err != nil {
			s.removeFiles()
			return nil, err
		}
		s.files = append(s.files, promptFile)
	}
	p, err := startProc(opt.Agent.Name, opt.Path, claudeArgs(opt, mcpFile, promptFile), opt.Dir, nil)
	if err != nil {
		s.removeFiles()
		return nil, err
	}
	s.p = p
	go s.read()

	var init claudeInit
	if err := s.control(ctx, map[string]any{"subtype": "initialize"}, &init); err != nil {
		s.Close()
		return nil, err
	}
	a := init.Account
	if checkLogin && a.APIProvider == "firstParty" && (a.TokenSource == "" || a.TokenSource == "none") && (a.APIKeySource == "" || a.APIKeySource == "none") {
		s.Close()
		return nil, notLoggedIn(opt.Agent, "")
	}
	for _, m := range init.Models {
		s.models = append(s.models, Model{ID: m.Value, Name: m.DisplayName})
	}
	return s, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func (s *claudeSession) removeFiles() {
	for _, f := range s.files {
		os.Remove(f)
	}
	s.files = nil
}

func (s *claudeSession) read() {
	defer close(s.readDone)
	for line := range s.p.lines {
		var l claudeLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		switch l.Type {
		case "control_response":
			var r claudeControlResponse
			json.Unmarshal(l.Response, &r)
			s.mu.Lock()
			ch := s.pending[r.RequestID]
			delete(s.pending, r.RequestID)
			s.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		case "control_request":
			// Nothing of ours asks (no permission prompt tool, no hooks of
			// the SDK's): an error for whatever it is.
			reply, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "error", "request_id": l.RequestID, "error": "not supported",
			}})
			s.p.write(reply)
		case "stream_event", "assistant", "result", "system":
			s.inbox.push(&l)
		}
	}
}

// control sends a control request and waits for its response.
func (s *claudeSession) control(ctx context.Context, request map[string]any, result any) error {
	s.mu.Lock()
	s.nextID++
	id := "fs-" + strconv.Itoa(s.nextID)
	ch := make(chan claudeControlResponse, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}
	line, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": id, "request": request})
	if err := s.p.write(line); err != nil {
		drop()
		return err
	}
	var r claudeControlResponse
	select {
	case r = <-ch:
	case <-ctx.Done():
		drop()
		return ctx.Err()
	case <-s.readDone:
		select {
		case r = <-ch:
		default:
			drop()
			return s.exitError()
		}
	}
	if r.Subtype == "error" {
		return fmt.Errorf("%s: %s: %s", s.opt.Agent.Name, request["subtype"], r.Error)
	}
	if result != nil && len(r.Response) > 0 {
		return json.Unmarshal(r.Response, result)
	}
	return nil
}

func (s *claudeSession) exitError() error {
	select {
	case <-s.p.done:
	case <-time.After(5 * time.Second):
	}
	return s.p.exitError()
}

func (s *claudeSession) Models() []Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Model(nil), s.models...)
}

func (s *claudeSession) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *claudeSession) SetModel(ctx context.Context, id string) error {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	model := id
	if model == "" {
		model = "default"
	}
	if err := s.control(ctx, map[string]any{"subtype": "set_model", "model": model}, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.model = id
	s.mu.Unlock()
	return nil
}

func (s *claudeSession) Prompt(ctx context.Context, text string, images []ai.Image, event func(Event)) error {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	// What is left of turns cancelled before their ends.
	for s.skip > 0 {
		l, err := s.inbox.pop(ctx, s.readDone)
		if err != nil {
			if err == errStopped {
				return s.exitError()
			}
			return err
		}
		if l.Type == "result" {
			s.skip--
		}
	}
	var content any = text
	if len(images) > 0 {
		var blocks []any
		for _, image := range images {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": image.MIME, "data": image.Base64()}})
		}
		content = append(blocks, map[string]any{"type": "text", "text": text})
	}
	line, _ := json.Marshal(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": content},
		"parent_tool_use_id": nil,
		"session_id":         "",
	})
	if err := s.p.write(line); err != nil {
		return err
	}
	t := claudeTurn{s: s, event: event, streamed: map[string]bool{}}
	for {
		l, err := s.inbox.pop(ctx, s.readDone)
		if err == errStopped {
			return s.exitError()
		}
		if err != nil {
			return s.cancel(ctx)
		}
		if done, err := t.handle(l); done {
			return err
		}
	}
}

// cancel interrupts the turn and waits a little for its end.
func (s *claudeSession) cancel(ctx context.Context) error {
	wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	s.control(wait, map[string]any{"subtype": "interrupt"}, nil)
	for {
		l, err := s.inbox.pop(wait, s.readDone)
		if err == errStopped {
			return s.exitError()
		}
		if err != nil {
			s.skip++ // its result is still to come
			return ctx.Err()
		}
		if l.Type == "result" {
			return ctx.Err()
		}
	}
}

// claudeTurn follows one turn's lines.
type claudeTurn struct {
	s        *claudeSession
	event    func(Event)
	text     separator
	thinking separator
	msgID    string
	streamed map[string]bool // messages whose text came as deltas
	err      error           // the turn's error, as an assistant line told
}

type claudeStreamEvent struct {
	Type    string `json:"type"`
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	ContentBlock struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

type claudeMessage struct {
	ID      string `json:"id"`
	Content []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
		Name     string `json:"name"`
	} `json:"content"`
}

func (t *claudeTurn) emit(kind EventKind, text string) {
	if text == "" {
		return
	}
	t.event(Event{Kind: kind, Text: text})
}

func (t *claudeTurn) toolCall(name string) {
	if bare, ok := mcpToolName(t.s.opt.MCP.Name, name); ok {
		name = bare
	}
	t.emit(EventToolCall, name)
}

// handle takes a line of the turn's, and says whether the turn is over.
func (t *claudeTurn) handle(l *claudeLine) (bool, error) {
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		return false, nil // a subagent's, which it has none of to run
	}
	switch l.Type {
	case "stream_event":
		var e claudeStreamEvent
		if json.Unmarshal(l.Event, &e) != nil {
			return false, nil
		}
		switch e.Type {
		case "message_start":
			t.msgID = e.Message.ID
		case "content_block_start":
			switch e.ContentBlock.Type {
			case "text":
				t.text.part()
			case "thinking":
				t.thinking.part()
			case "tool_use", "server_tool_use":
				t.toolCall(e.ContentBlock.Name)
			}
		case "content_block_delta":
			switch e.Delta.Type {
			case "text_delta":
				t.streamed[t.msgID] = true
				t.emit(EventText, t.text.next(e.Delta.Text))
			case "thinking_delta":
				t.streamed[t.msgID] = true
				t.emit(EventThinking, t.thinking.next(e.Delta.Thinking))
			}
		}
	case "assistant":
		var m claudeMessage
		json.Unmarshal(l.Message, &m)
		if l.Error == "authentication_failed" {
			t.err = notLoggedIn(t.s.opt.Agent, assistantText(m))
		}
		if t.streamed[m.ID] {
			return false, nil
		}
		// A message that did not stream, as claude's own notices.
		for _, c := range m.Content {
			switch c.Type {
			case "text":
				t.text.part()
				t.emit(EventText, t.text.next(c.Text))
			case "thinking":
				t.thinking.part()
				t.emit(EventThinking, t.thinking.next(c.Thinking))
			case "tool_use":
				t.toolCall(c.Name)
			}
		}
	case "result":
		for _, d := range l.Denials {
			name := d.ToolName
			if bare, ok := mcpToolName(t.s.opt.MCP.Name, name); ok {
				name = bare
			}
			t.emit(EventRefused, name)
		}
		if !l.IsError && l.Subtype == "success" {
			return true, nil
		}
		if t.err != nil {
			return true, t.err
		}
		var msg string
		json.Unmarshal(l.Result, &msg)
		if strings.Contains(msg, "Not logged in") || strings.Contains(msg, "/login") {
			return true, notLoggedIn(t.s.opt.Agent, msg)
		}
		if msg == "" {
			msg = l.Subtype
			if l.TerminalReason != "" {
				msg += " (" + l.TerminalReason + ")"
			}
		}
		return true, fmt.Errorf("%s: %s", t.s.opt.Agent.Name, msg)
	}
	return false, nil
}

func assistantText(m claudeMessage) string {
	var b strings.Builder
	for _, c := range m.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

func (s *claudeSession) Close() error {
	s.closeOnce.Do(func() {
		s.p.close()
		select {
		case <-s.readDone:
		case <-time.After(5 * time.Second):
		}
		s.removeFiles()
	})
	return nil
}

var _ Session = (*claudeSession)(nil)
