package aicli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/ai"
)

// The Agent Client Protocol driver (agy acp, opencode acp, gemini --acp,
// qwen --acp, or the user's own command): JSON-RPC 2.0 over stdio. One ACP
// session, a session/prompt each turn, its session/update notifications
// until the prompt's response. The client offers no file system and no
// terminal, permission requests are allowed for the app's MCP server's
// tools only, and the rest are rejected.

const acpPromptFile = "finallyshell-instructions.md"

type acpSession struct {
	opt  Options
	p    *proc
	conn *rpcConn
	id   string
	file string

	// prefix is the system prompt still to go before the first prompt,
	// for an agent with no way of its own to take it.
	prefix string
	// switcher is how the agent switches models: "set_model",
	// "set_config_option", or "" for not at all.
	switcher string
	canClose bool
	// images is set for an agent that takes images in a prompt.
	images bool

	turnMu sync.Mutex

	mu     sync.Mutex
	model  string
	models []Model

	closeOnce sync.Once
}

// acpInitResult is what an agent's initialize tells.
type acpInitResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		PromptCapabilities struct {
			Image bool `json:"image"`
		} `json:"promptCapabilities"`
		SessionCapabilities struct {
			Close  json.RawMessage `json:"close"`
			Delete json.RawMessage `json:"delete"`
		} `json:"sessionCapabilities"`
		Meta struct {
			Antigravity struct {
				SystemPrompt struct {
					Append bool `json:"append"`
				} `json:"systemPrompt"`
			} `json:"antigravity"`
		} `json:"_meta"`
	} `json:"agentCapabilities"`
	AuthMethods []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"authMethods"`
}

// acpNewResult is what session/new gives: the models, in either of the
// ways agents list them.
type acpNewResult struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
		} `json:"availableModels"`
		CurrentModelID string `json:"currentModelId"`
	} `json:"models"`
	ConfigOptions []struct {
		ID           string `json:"id"`
		Category     string `json:"category"`
		Type         string `json:"type"`
		CurrentValue any    `json:"currentValue"`
		Options      []struct {
			Value any    `json:"value"`
			Name  string `json:"name"`
		} `json:"options"`
	} `json:"configOptions"`
}

// models are the models the result lists, and how to switch among them.
func (r *acpNewResult) models() ([]Model, string) {
	if r.Models != nil && len(r.Models.AvailableModels) > 0 {
		var models []Model
		for _, m := range r.Models.AvailableModels {
			models = append(models, Model{ID: m.ModelID, Name: modelName(m.ModelID, m.Name)})
		}
		return models, "set_model"
	}
	for _, o := range r.ConfigOptions {
		if o.ID != "model" || o.Type != "select" {
			continue
		}
		var models []Model
		for _, v := range o.Options {
			if id, ok := v.Value.(string); ok {
				models = append(models, Model{ID: id, Name: modelName(id, v.Name)})
			}
		}
		return models, "set_config_option"
	}
	return nil, ""
}

func modelName(id, name string) string {
	if name == id {
		return ""
	}
	return name
}

func acpInitialize(ctx context.Context, c *rpcConn, agent Agent) (*acpInitResult, error) {
	var r acpInitResult
	err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "finallyshell", "title": "Finallyshell", "version": "1.0.0"},
	}, &r)
	if err != nil {
		return nil, acpError(agent, err)
	}
	return &r, nil
}

// acpError is err as the agent's: a login's when it asks for one.
func acpError(agent Agent, err error) error {
	if e, ok := err.(*rpcError); ok {
		msg := strings.ToLower(e.Message)
		if e.Code == rpcAuthRequired || strings.Contains(msg, "auth") || strings.Contains(msg, "log in") || strings.Contains(msg, "login") {
			return notLoggedIn(agent, e.Message)
		}
		return fmt.Errorf("%s: %w", agent.Name, e)
	}
	return err
}

// acpEnv is what an agent's process gets in its environment: OpenCode
// its permissions (none of its own tools, the app's MCP server's all) and
// the system prompt's file, as inline config.
func acpEnv(opt Options, promptFile string) []string {
	if opt.Agent.ID != "opencode" {
		return nil
	}
	// In order: the last rule that matches wins.
	var b strings.Builder
	b.WriteString(`{"permission":{"*":"deny"`)
	for _, tool := range []string{"bash", "shell", "read", "edit", "write", "patch", "glob", "grep", "list",
		"lsp", "webfetch", "websearch", "codesearch", "task", "todowrite", "todoread", "skill",
		"execute", "external_directory", "doom_loop", "question"} {
		fmt.Fprintf(&b, `,%q:"deny"`, tool)
	}
	if opt.MCP.Name != "" {
		fmt.Fprintf(&b, `,%q:"allow"`, opt.MCP.Name+"_*")
	}
	b.WriteString(`}`)
	if promptFile != "" {
		data, _ := json.Marshal([]string{promptFile})
		b.WriteString(`,"instructions":`)
		b.Write(data)
	}
	b.WriteString(`}`)
	return []string{"OPENCODE_CONFIG_CONTENT=" + b.String()}
}

func acpMCPServers(m MCPServer) []any {
	if m.Command == "" {
		return []any{}
	}
	keys := make([]string, 0, len(m.Env))
	for k := range m.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := []any{}
	for _, k := range keys {
		env = append(env, map[string]any{"name": k, "value": m.Env[k]})
	}
	return []any{map[string]any{"name": m.Name, "command": m.Command, "args": nonNil(m.Args), "env": env}}
}

func startACP(ctx context.Context, opt Options) (*acpSession, error) {
	s := &acpSession{opt: opt}
	if opt.SystemPrompt != "" && opt.Agent.ID == "opencode" {
		s.file = filepath.Join(opt.Dir, acpPromptFile)
		if err := os.WriteFile(s.file, []byte(opt.SystemPrompt), 0o600); err != nil {
			return nil, err
		}
	}
	p, err := startProc(opt.Agent.Name, opt.Path, opt.Agent.Args, opt.Dir, acpEnv(opt, s.file))
	if err != nil {
		s.removeFile()
		return nil, err
	}
	s.p = p
	s.conn = newRPCConn(p, "2.0", s.handle).listen()
	if err := s.start(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *acpSession) start(ctx context.Context) error {
	init, err := acpInitialize(ctx, s.conn, s.opt.Agent)
	if err != nil {
		return err
	}
	s.canClose = len(init.AgentCapabilities.SessionCapabilities.Close) > 0
	s.images = init.AgentCapabilities.PromptCapabilities.Image
	params := map[string]any{"cwd": s.opt.Dir, "mcpServers": acpMCPServers(s.opt.MCP)}
	switch {
	case s.opt.SystemPrompt == "" || s.file != "":
	case init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append:
		params["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": s.opt.SystemPrompt}}}
	default:
		s.prefix = s.opt.SystemPrompt
	}
	var r acpNewResult
	if err := s.conn.call(ctx, "session/new", params, &r); err != nil {
		return acpError(s.opt.Agent, err)
	}
	if r.SessionID == "" {
		return fmt.Errorf("%s: session/new gave no session", s.opt.Agent.Name)
	}
	s.id = r.SessionID
	s.models, s.switcher = r.models()
	if s.opt.Model != "" {
		if err := s.setModel(ctx, s.opt.Model); err != nil {
			return err
		}
	}
	return nil
}

// ours says whether a tool call is of the app's MCP server's, by its
// name: the tool's own name for it where the agent gives one, else its
// title, which for another tool may be the command it runs, so only a
// bare name counts.
func (s *acpSession) ours(call acpToolCall) (string, bool) {
	if call.Name != "" {
		return mcpToolName(s.opt.MCP.Name, call.Name)
	}
	if call.Kind != "" && call.Kind != "other" {
		return call.Title, false
	}
	bare, ok := mcpToolName(s.opt.MCP.Name, call.Title)
	if !ok || !isIdentifier(bare) {
		return call.Title, false
	}
	return bare, true
}

func isIdentifier(s string) bool {
	for _, r := range s {
		if !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return s != ""
}

type acpToolCall struct {
	ToolCallID string `json:"toolCallId"`
	Title      string `json:"title"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
}

// handle answers the agent's requests: permissions, for the app's MCP
// server's tools only; there is no file system or terminal to lend it.
func (s *acpSession) handle(m *rpcMessage) (any, *rpcError) {
	refuse := func(name string) { s.conn.inbox.push(eventMessage(EventRefused, name)) }
	switch {
	case m.Method == "session/request_permission":
		var p struct {
			ToolCall acpToolCall `json:"toolCall"`
			Options  []struct {
				OptionID string `json:"optionId"`
				Kind     string `json:"kind"`
			} `json:"options"`
		}
		json.Unmarshal(m.Params, &p)
		name, ok := s.ours(p.ToolCall)
		pick := func(kinds ...string) string {
			for _, k := range kinds {
				for _, o := range p.Options {
					if o.Kind == k {
						return o.OptionID
					}
				}
			}
			return ""
		}
		id := ""
		if ok {
			id = pick("allow_once", "allow_always")
		} else {
			refuse(name)
			id = pick("reject_once", "reject_always")
		}
		if id == "" {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": id}}, nil
	case strings.HasPrefix(m.Method, "fs/"), strings.HasPrefix(m.Method, "terminal/"):
		refuse(m.Method)
		return nil, &rpcError{Code: -32601, Message: "this client offers no file system and no terminal"}
	}
	return nil, &rpcError{Code: -32601, Message: "method not found: " + m.Method}
}

func (s *acpSession) Models() []Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Model(nil), s.models...)
}

func (s *acpSession) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *acpSession) SetModel(ctx context.Context, id string) error {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	return s.setModel(ctx, id)
}

func (s *acpSession) setModel(ctx context.Context, id string) error {
	var err error
	switch s.switcher {
	case "set_model":
		err = s.conn.call(ctx, "session/set_model", map[string]any{"sessionId": s.id, "modelId": id}, nil)
	case "set_config_option":
		err = s.conn.call(ctx, "session/set_config_option", map[string]any{"sessionId": s.id, "configId": "model", "value": id}, nil)
	default:
		return fmt.Errorf("%s does not switch models", s.opt.Agent.Name)
	}
	if err != nil {
		return acpError(s.opt.Agent, err)
	}
	s.mu.Lock()
	s.model = id
	s.mu.Unlock()
	return nil
}

func (s *acpSession) Prompt(ctx context.Context, text string, images []ai.Image, event func(Event)) error {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if len(images) > 0 && !s.images {
		return fmt.Errorf("%s: %w", s.opt.Agent.Name, ErrNoImages)
	}
	if s.prefix != "" {
		text = "<system-instructions>\n" + s.prefix + "\n</system-instructions>\n\n" + text
	}
	prompt := []any{map[string]any{"type": "text", "text": text}}
	for _, image := range images {
		prompt = append(prompt, map[string]any{"type": "image", "mimeType": image.MIME, "data": image.Base64()})
	}
	id, err := s.conn.startQueued("session/prompt", map[string]any{
		"sessionId": s.id,
		"prompt":    prompt,
	})
	if err != nil {
		return err
	}
	s.prefix = ""
	t := acpTurn{s: s, event: event}
	for {
		m, err := s.conn.inbox.pop(ctx, s.conn.readDone)
		if err == errStopped {
			return s.conn.exitError()
		}
		if err != nil {
			return s.cancel(ctx, id)
		}
		if m.Method == "" {
			if string(m.ID) != id {
				continue // a cancelled turn's
			}
			return t.end(ctx, m)
		}
		t.handle(m)
	}
}

// cancel cancels the turn and waits a little for its end.
func (s *acpSession) cancel(ctx context.Context, id string) error {
	s.conn.notify("session/cancel", map[string]any{"sessionId": s.id})
	wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	for {
		m, err := s.conn.inbox.pop(wait, s.conn.readDone)
		if err == errStopped {
			return s.conn.exitError()
		}
		if err != nil || m.Method == "" && string(m.ID) == id {
			return ctx.Err()
		}
	}
}

// acpTurn follows one turn's updates.
type acpTurn struct {
	s     *acpSession
	event func(Event)
	text  separator
	// said is the reply's text, for the account notices some tools reply
	// with in place of an error.
	said strings.Builder
}

type acpUpdate struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		SessionUpdate string `json:"sessionUpdate"`
		Content       struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		acpToolCall
	} `json:"update"`
}

func (t *acpTurn) handle(m *rpcMessage) {
	if m.Method == eventMethod {
		t.event(decodeEvent(m))
		return
	}
	if m.Method != "session/update" {
		return
	}
	var u acpUpdate
	if json.Unmarshal(m.Params, &u) != nil || u.SessionID != t.s.id {
		return
	}
	switch u.Update.SessionUpdate {
	case "agent_message_chunk":
		if u.Update.Content.Type == "text" && u.Update.Content.Text != "" {
			t.said.WriteString(u.Update.Content.Text)
			t.event(Event{Kind: EventText, Text: t.text.next(u.Update.Content.Text)})
		}
	case "agent_thought_chunk":
		if u.Update.Content.Type == "text" && u.Update.Content.Text != "" {
			t.event(Event{Kind: EventThinking, Text: u.Update.Content.Text})
		}
	case "tool_call":
		name, _ := t.s.ours(u.Update.acpToolCall)
		if name == "" {
			name = u.Update.Kind
		}
		t.event(Event{Kind: EventToolCall, Text: name})
		t.text.part()
	}
}

// end is the turn's end, as the prompt's response tells it.
func (t *acpTurn) end(ctx context.Context, m *rpcMessage) error {
	if m.Error != nil {
		return acpError(t.s.opt.Agent, m.Error)
	}
	var r struct {
		StopReason string `json:"stopReason"`
	}
	json.Unmarshal(m.Result, &r)
	// agy answers a turn its account may not take (no license, a region
	// it is not offered in) with a notice, not an error.
	if notice := accountNotice(t.said.String()); notice != "" {
		return notLoggedIn(t.s.opt.Agent, notice)
	}
	switch r.StopReason {
	case "refusal":
		return fmt.Errorf("%s: the model refused to answer", t.s.opt.Agent.Name)
	case "cancelled":
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (s *acpSession) removeFile() {
	if s.file != "" {
		os.Remove(s.file)
	}
}

func (s *acpSession) Close() error {
	s.closeOnce.Do(func() {
		if s.conn != nil && s.id != "" && s.canClose {
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			s.conn.call(ctx, "session/close", map[string]any{"sessionId": s.id}, nil)
			stop()
		}
		s.p.close()
		if s.conn != nil {
			select {
			case <-s.conn.readDone:
			case <-time.After(5 * time.Second):
			}
		}
		s.removeFile()
	})
	return nil
}

// listACPModels starts the agent and a session for its models.
func listACPModels(ctx context.Context, found Found) ([]Model, error) {
	dir, err := os.MkdirTemp("", "finallyshell-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	p, err := startProc(found.Name, found.Path, found.Args, dir, nil)
	if err != nil {
		return nil, err
	}
	c := newRPCConn(p, "2.0", nil).listen()
	defer func() {
		p.close()
		select {
		case <-c.readDone:
		case <-time.After(5 * time.Second):
		}
	}()
	init, err := acpInitialize(ctx, c, found.Agent)
	if err != nil {
		return nil, err
	}
	var r acpNewResult
	if err := c.call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, &r); err != nil {
		return nil, acpError(found.Agent, err)
	}
	models, _ := r.models()
	// The session was only for the list: none of the user's to keep.
	caps := init.AgentCapabilities.SessionCapabilities
	end, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if len(caps.Close) > 0 {
		c.call(end, "session/close", map[string]any{"sessionId": r.SessionID}, nil)
	}
	if len(caps.Delete) > 0 {
		c.call(end, "session/delete", map[string]any{"sessionId": r.SessionID}, nil)
	}
	return models, nil
}

var _ Session = (*acpSession)(nil)
