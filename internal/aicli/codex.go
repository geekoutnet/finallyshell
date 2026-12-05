package aicli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/ai"
)

// The Codex CLI driver: codex app-server, JSON-RPC over stdio. One thread
// for the session, a turn/start each turn, its notifications until
// turn/completed. Its shell is off and its other local tools with it
// (thread config features), the user's other MCP servers are disabled,
// the app's MCP server is given in the thread's config, and approvals
// come to the driver: it accepts the app's MCP server's tool calls and
// declines every command, file change and permission, which would be on
// this computer.

type codexSession struct {
	opt  Options
	p    *proc
	conn *rpcConn

	thread string

	turnMu sync.Mutex

	mu     sync.Mutex
	model  string
	models []Model
}

// codexInitialize is the client's initialize request.
func codexInitialize(ctx context.Context, c *rpcConn) error {
	err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "finallyshell", "title": "Finallyshell", "version": "1.0.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}, nil)
	if err != nil {
		return err
	}
	return c.notify("initialized", nil)
}

// codexModels lists the models, page by page.
func codexModels(ctx context.Context, c *rpcConn) ([]Model, error) {
	var models []Model
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var r struct {
			Data []struct {
				ID          string `json:"id"`
				Model       string `json:"model"`
				DisplayName string `json:"displayName"`
				Hidden      bool   `json:"hidden"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.call(ctx, "model/list", params, &r); err != nil {
			return nil, err
		}
		for _, m := range r.Data {
			if m.Hidden {
				continue
			}
			id := m.ID
			if id == "" {
				id = m.Model
			}
			name := m.DisplayName
			if name == id {
				name = ""
			}
			models = append(models, Model{ID: id, Name: name})
		}
		if r.NextCursor == nil || *r.NextCursor == "" {
			break
		}
		cursor = *r.NextCursor
	}
	return models, nil
}

// codexFeaturesOff are Codex's features with tools that act on this
// computer or need it, off for the thread. Codex warns of and ignores
// those a version does not know (as a thread's config; on the command
// line they would fail).
var codexFeaturesOff = []string{
	"shell_tool", "unified_exec", "apps", "plugins", "browser_use", "browser_use_external",
	"computer_use", "in_app_browser", "image_generation", "view_image", "multi_agent",
	"multi_agent_v2", "goals", "memories", "code_mode", "tool_suggest",
	"skill_mcp_dependency_install", "request_permissions_tool",
}

func startCodex(ctx context.Context, opt Options) (*codexSession, error) {
	s := &codexSession{opt: opt, model: opt.Model}
	p, err := startProc(opt.Agent.Name, opt.Path, opt.Agent.Args, opt.Dir, nil)
	if err != nil {
		return nil, err
	}
	s.p = p
	s.conn = newRPCConn(p, "", s.handle).listen()
	if err := s.start(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *codexSession) start(ctx context.Context) error {
	c := s.conn
	if err := codexInitialize(ctx, c); err != nil {
		return err
	}
	var account struct {
		Account            json.RawMessage `json:"account"`
		RequiresOpenaiAuth bool            `json:"requiresOpenaiAuth"`
	}
	if err := c.call(ctx, "account/read", map[string]any{}, &account); err == nil {
		if account.RequiresOpenaiAuth && (len(account.Account) == 0 || string(account.Account) == "null") {
			return notLoggedIn(s.opt.Agent, "")
		}
	}
	if models, err := codexModels(ctx, c); err == nil {
		s.models = models
	}

	// The user's MCP servers stay off: only the app's is the model's.
	servers := map[string]any{}
	var cfg struct {
		Config struct {
			MCPServers map[string]json.RawMessage `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := c.call(ctx, "config/read", map[string]any{"cwd": s.opt.Dir}, &cfg); err == nil {
		for name := range cfg.Config.MCPServers {
			if name != s.opt.MCP.Name {
				servers[name] = map[string]any{"enabled": false}
			}
		}
	}
	if s.opt.MCP.Command != "" {
		servers[s.opt.MCP.Name] = map[string]any{
			"command": s.opt.MCP.Command,
			"args":    nonNil(s.opt.MCP.Args),
			"env":     nonNilMap(s.opt.MCP.Env),
			"enabled": true,
		}
	}
	features := map[string]bool{}
	for _, f := range codexFeaturesOff {
		features[f] = false
	}
	params := map[string]any{
		"cwd": s.opt.Dir,
		// Approvals come to the driver, not to a reviewer model.
		"approvalPolicy":    "on-request",
		"approvalsReviewer": "user",
		"sandbox":           "read-only",
		"ephemeral":         true,
		"config": map[string]any{
			"mcp_servers": servers,
			"web_search":  "disabled",
			"features":    features,
		},
	}
	if s.opt.SystemPrompt != "" {
		params["developerInstructions"] = s.opt.SystemPrompt
	}
	if s.opt.Model != "" {
		params["model"] = s.opt.Model
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.call(ctx, "thread/start", params, &thread); err != nil {
		return err
	}
	if thread.Thread.ID == "" {
		return fmt.Errorf("%s: thread/start gave no thread", s.opt.Agent.Name)
	}
	s.thread = thread.Thread.ID
	return nil
}

// handle answers Codex's requests: approvals, all but the app's MCP
// server's tool calls declined.
func (s *codexSession) handle(m *rpcMessage) (any, *rpcError) {
	var p struct {
		ServerName string `json:"serverName"`
		Meta       struct {
			Kind     string `json:"codex_approval_kind"`
			ToolName string `json:"tool_name"`
		} `json:"_meta"`
		Command string `json:"command"`
	}
	json.Unmarshal(m.Params, &p)
	refuse := func(name string) { s.conn.inbox.push(eventMessage(EventRefused, name)) }
	switch m.Method {
	case "mcpServer/elicitation/request":
		if p.ServerName == s.opt.MCP.Name && p.Meta.Kind == "mcp_tool_call" {
			return map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}, nil
		}
		if p.Meta.Kind == "mcp_tool_call" {
			refuse(p.ServerName + "." + p.Meta.ToolName)
		}
		return map[string]any{"action": "decline", "content": nil, "_meta": nil}, nil
	case "item/commandExecution/requestApproval":
		refuse("shell")
		return map[string]any{"decision": "decline"}, nil
	case "item/fileChange/requestApproval":
		refuse("apply_patch")
		return map[string]any{"decision": "decline"}, nil
	case "item/permissions/requestApproval":
		refuse("permissions")
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}, nil
	case "execCommandApproval":
		refuse("shell")
		return map[string]any{"decision": map[string]any{"denied": map[string]any{"rejection": "Nothing runs on this computer."}}}, nil
	case "applyPatchApproval":
		refuse("apply_patch")
		return map[string]any{"decision": map[string]any{"denied": map[string]any{"rejection": "Nothing changes on this computer."}}}, nil
	case "item/tool/requestUserInput":
		return map[string]any{"answers": map[string]any{}}, nil
	}
	return nil, &rpcError{Code: -32601, Message: "not supported: " + m.Method}
}

func (s *codexSession) Models() []Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Model(nil), s.models...)
}

func (s *codexSession) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// SetModel takes effect with the next turn, which names it.
func (s *codexSession) SetModel(ctx context.Context, id string) error {
	s.mu.Lock()
	s.model = id
	s.mu.Unlock()
	return nil
}

type codexTurnParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	ItemID   string `json:"itemId"`
	Delta    string `json:"delta"`
	Item     struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Text   string `json:"text"`
		Server string `json:"server"`
		Tool   string `json:"tool"`
	} `json:"item"`
	Turn struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Error  *codexTurnError `json:"error"`
	} `json:"turn"`
	Error     *codexTurnError `json:"error"`
	WillRetry bool            `json:"willRetry"`
}

type codexTurnError struct {
	Message           string          `json:"message"`
	CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
	AdditionalDetails string          `json:"additionalDetails"`
}

// err is the turn's error, a login's when Codex was refused for one.
func (e *codexTurnError) err(agent Agent) error {
	info := string(e.CodexErrorInfo)
	if strings.Contains(info, `"unauthorized"`) || strings.Contains(info, `"httpStatusCode":401`) {
		return notLoggedIn(agent, e.Message)
	}
	return fmt.Errorf("%s: %s", agent.Name, e.Message)
}

func (s *codexSession) Prompt(ctx context.Context, text string, images []ai.Image, event func(Event)) error {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	input := []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}}
	for _, image := range images {
		input = append(input, map[string]any{"type": "image", "url": image.DataURL()})
	}
	params := map[string]any{"threadId": s.thread, "input": input}
	if model := s.Model(); model != "" {
		params["model"] = model
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	// Not ctx: a turn that starts after all must be known to be stopped.
	startCtx, stop := context.WithTimeout(context.Background(), time.Minute)
	err := s.conn.call(startCtx, "turn/start", params, &started)
	stop()
	if err != nil {
		return err
	}
	t := codexTurn{s: s, id: started.Turn.ID, event: event, deltas: map[string]bool{}}
	for {
		m, err := s.conn.inbox.pop(ctx, s.conn.readDone)
		if err == errStopped {
			return s.conn.exitError()
		}
		if err != nil {
			return s.cancel(ctx, t.id)
		}
		if done, err := t.handle(m); done {
			return err
		}
	}
}

// cancel interrupts the turn and waits a little for its end.
func (s *codexSession) cancel(ctx context.Context, turn string) error {
	wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	s.conn.call(wait, "turn/interrupt", map[string]any{"threadId": s.thread, "turnId": turn}, nil)
	for {
		m, err := s.conn.inbox.pop(wait, s.conn.readDone)
		if err == errStopped {
			return s.conn.exitError()
		}
		if err != nil {
			return ctx.Err() // later turns pass over what is left of it
		}
		if m.Method == "turn/completed" {
			var p codexTurnParams
			json.Unmarshal(m.Params, &p)
			if p.Turn.ID == turn {
				return ctx.Err()
			}
		}
	}
}

// codexTurn follows one turn's notifications.
type codexTurn struct {
	s        *codexSession
	id       string
	event    func(Event)
	text     separator
	thinking separator
	textItem string
	thought  string
	deltas   map[string]bool // items whose text came as deltas
	err      error
}

func (t *codexTurn) emit(kind EventKind, text string) {
	if text != "" {
		t.event(Event{Kind: kind, Text: text})
	}
}

// handle takes a notification, and says whether the turn is over.
func (t *codexTurn) handle(m *rpcMessage) (bool, error) {
	if m.Method == eventMethod {
		ev := decodeEvent(m)
		t.event(ev)
		return false, nil
	}
	var p codexTurnParams
	if json.Unmarshal(m.Params, &p) != nil {
		return false, nil
	}
	if p.ThreadID != "" && p.ThreadID != t.s.thread {
		return false, nil
	}
	turn := p.TurnID
	if m.Method == "turn/completed" {
		turn = p.Turn.ID
	}
	if turn != "" && turn != t.id {
		return false, nil // a turn given up on
	}
	switch m.Method {
	case "item/agentMessage/delta":
		if p.ItemID != t.textItem {
			t.textItem = p.ItemID
			t.text.part()
		}
		t.deltas[p.ItemID] = true
		t.emit(EventText, t.text.next(p.Delta))
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if p.ItemID != t.thought {
			t.thought = p.ItemID
			t.thinking.part()
		}
		t.emit(EventThinking, t.thinking.next(p.Delta))
	case "item/started":
		switch p.Item.Type {
		case "mcpToolCall":
			if p.Item.Server == t.s.opt.MCP.Name {
				t.emit(EventToolCall, p.Item.Tool)
			} else {
				t.emit(EventToolCall, p.Item.Server+"."+p.Item.Tool)
			}
		case "commandExecution":
			t.emit(EventToolCall, "shell")
		case "fileChange":
			t.emit(EventToolCall, "apply_patch")
		case "dynamicToolCall":
			t.emit(EventToolCall, p.Item.Tool)
		case "webSearch":
			t.emit(EventToolCall, "web_search")
		case "imageGeneration":
			t.emit(EventToolCall, "image_generation")
		}
	case "item/completed":
		if p.Item.Type == "agentMessage" && !t.deltas[p.Item.ID] && p.Item.Text != "" {
			t.text.part()
			t.emit(EventText, t.text.next(p.Item.Text))
		}
	case "error":
		if p.Error != nil && !p.WillRetry {
			t.err = p.Error.err(t.s.opt.Agent)
		}
	case "turn/completed":
		switch p.Turn.Status {
		case "completed":
			return true, nil
		case "interrupted":
			return true, fmt.Errorf("%s: the turn was interrupted", t.s.opt.Agent.Name)
		}
		if p.Turn.Error != nil {
			return true, p.Turn.Error.err(t.s.opt.Agent)
		}
		if t.err != nil {
			return true, t.err
		}
		return true, fmt.Errorf("%s: the turn %s", t.s.opt.Agent.Name, p.Turn.Status)
	}
	return false, nil
}

func (s *codexSession) Close() error {
	s.p.close()
	select {
	case <-s.conn.readDone:
	case <-time.After(5 * time.Second):
	}
	return nil
}

// listCodexModels starts app-server for its model list.
func listCodexModels(ctx context.Context, found Found, dir string) ([]Model, error) {
	p, err := startProc(found.Name, found.Path, found.Args, dir, nil)
	if err != nil {
		return nil, err
	}
	c := newRPCConn(p, "", nil).listen()
	defer func() {
		p.close()
		<-c.readDone
	}()
	if err := codexInitialize(ctx, c); err != nil {
		return nil, err
	}
	return codexModels(ctx, c)
}

var _ Session = (*codexSession)(nil)
