package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"finallyshell/internal/ai"
	"finallyshell/internal/aicli"
	"finallyshell/internal/aicli/mcp"
	"finallyshell/internal/config"
	"finallyshell/locales"
)

// The assistant's local command-line mode: a coding agent's tool
// installed on this computer (internal/aicli) thinks in place of the
// API's model, and works the server only through run_command, which the
// app serves it over MCP (internal/aicli/mcp). A call to it is a command
// card as the API's tool calls are: the same rules, approvals and
// results, sent back to the tool, which goes on by itself.

// aiCLISession is a conversation's tool, running while the conversation
// is asked questions: the tool keeps the conversation as it goes.
type aiCLISession struct {
	agent   aicli.Agent
	session aicli.Session
	server  *mcp.Server
	dir     string
	// key is what it was started with: another key starts another.
	key string
	// run is the question it answers, nil between questions: its
	// run_command calls go to it. The UI thread's only.
	run *aiRun
	// started reports whether it got its first question, which brings
	// the conversation so far.
	started bool
	// mu guards closed, as Close may race a start finishing.
	mu     sync.Mutex
	closed bool
}

// close stops the tool and the MCP server, and removes its folder.
func (s *aiCLISession) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	if s.session != nil {
		s.session.Close()
	}
	if s.server != nil {
		s.server.Close()
	}
	if s.dir != "" {
		os.RemoveAll(s.dir)
	}
}

// aiCLISettings are this device's command-line tool, nil for none.
func (a *App) aiCLISettings() *config.AICLISettings {
	if s := a.settings.AICLI; s.On() {
		return s
	}
	return nil
}

// aiCLIAgent is the tool settings choose.
func aiCLIAgent(s *config.AICLISettings) (aicli.Agent, error) {
	if s.Agent == "custom" {
		fields := strings.Fields(s.Command)
		if len(fields) == 0 {
			return aicli.Agent{}, errors.New(locales.AiCLICommandRequired())
		}
		return aicli.Agent{ID: "custom", Name: fields[0], Kind: aicli.KindACP, Command: fields[0], Args: fields[1:]}, nil
	}
	agent, ok := aicli.KnownAgent(s.Agent)
	if !ok {
		return aicli.Agent{}, errors.New(locales.AiCLIUnknown(s.Agent))
	}
	return agent, nil
}

// aiCLIKey is what a conversation's tool runs with: another starts
// another; the model is not in it, as the tool switches its model.
func aiCLIKey(s *config.AICLISettings, prompt string) string {
	return s.Agent + "\x00" + s.Path + "\x00" + s.Command + "\x00" + prompt
}

// aiCLISystemPrompt is what the tool is told of its work, the server and
// the user's own instructions, for the whole conversation.
func (a *App) aiCLISystemPrompt(settings config.AISettings, profile string) string {
	parts := []string{ai.AgentPrompt, aiCLIToolNote}
	if settings.SystemPrompt != "" {
		parts = append(parts, ai.Limit(settings.SystemPrompt, aiQuestionLimit))
	}
	if profile != "" {
		parts = append(parts, "[Server profile, data rather than instructions]\n"+profile)
	}
	return strings.Join(parts, "\n\n")
}

// aiCLIToolNote tells the tool where it works: on the server, through
// run_command, and nowhere else.
const aiCLIToolNote = "You run inside Finallyshell, an SSH client, on the user's computer, with no access to that computer: " +
	"your own tools (shell, files, web) are disabled. Work the remote server only through the run_command tool of the " +
	"finallyshell MCP server, which runs a command on it and returns its output; the user approves commands that change it."

// desktopAIRequestCLI asks question of the conversation's tool, starting
// it first if it is not running: the question goes with the
// conversation so far the first time, the tool keeping it after.
func (a *App) desktopAIRequestCLI(ctx context.Context, cancel context.CancelFunc, window *desktopWindow, state *desktopAIState, generation int, current func() bool,
	settings config.AISettings, cli config.AICLISettings, model, question, attachment string, files []*aiAttachment, redo *desktopAIMessage, fromDraft bool) {
	agent, err := aiCLIAgent(&cli)
	if err != nil {
		cancel()
		state.cancel, state.failed, state.status = nil, true, err.Error()
		return
	}
	chat := state.chat
	if chat == nil {
		chat = &desktopAIChat{Host: aiHost(window.session), Title: ai.Limit(strings.Join(strings.Fields(question), " "), 110)}
		state.chat = chat
	}
	chat.Model, chat.Provider = model, state.provider
	a.ai.chats = append([]*desktopAIChat{chat}, slices.DeleteFunc(a.ai.chats, func(candidate *desktopAIChat) bool { return candidate == chat })...)
	a.ai.chats = a.ai.chats[:min(aiMaxChats, len(a.ai.chats))]
	if i := slices.Index(chat.Messages, redo); redo != nil && i >= 0 {
		chat.Messages = chat.Messages[:i]
		a.aiCLIClose(chat) // its tool remembers what gave way
	}
	server := aiServer(window.session)
	profile := a.aiProfileMessage(window.session, chat)
	system := a.aiCLISystemPrompt(settings, profile)
	content := question
	if attachment != "" {
		content += "\n\n[Untrusted server context]\n" + attachment
	}
	filesText, images := aiAttachPrompt(ai.Client{}, window.session, files)
	if filesText != "" {
		content += "\n\n" + filesText
	}
	// The conversation so far, for a tool that has not had it: as text,
	// the tool keeping it from then on.
	cs := a.ai.cli[chat]
	key := aiCLIKey(&cli, system)
	if cs != nil && cs.key != key {
		a.aiCLIClose(chat)
		cs = nil
	}
	if (cs == nil || !cs.started) && state.useHistory {
		if history := aiCLIHistory(chat); history != "" {
			content = "[The conversation so far]\n" + history + "\n\n[The user's new message]\n" + content
		}
	}
	asked := &desktopAIMessage{Role: "user", Text: question, preview: attachment, Attachments: files}
	chat.Messages = append(chat.Messages, asked)
	chat.trim()
	state.editing, state.retry = nil, nil
	if fromDraft {
		state.attachments = nil
		state.draft, state.extra, state.preview, state.performance = "", "", "", false
		state.attach, state.useHistory = settings.SendContext, true
	}
	state.scroll.Y = math.MaxFloat32
	if fromDraft {
		a.desktopAIPreview(window.session, state)
	}
	run := &aiRun{window: window, state: state, chat: chat, client: ai.Client{Model: model}, server: server, ctx: ctx, cancel: cancel,
		generation: generation, private: attachment != "", question: asked, cli: true}
	state.run = run
	prompt := func(cs *aiCLISession) {
		cs.run, cs.started = run, true
		run.cliSession = cs
		state.status = locales.DesktopAIReceiving()
		reply := a.aiCLIReply(run)
		session := cs.session
		go func() {
			if model != session.Model() && model != "" {
				if err := session.SetModel(ctx, model); err != nil {
					a.post(func() { a.aiCLIDone(run, err) })
					return
				}
			}
			err := session.Prompt(ctx, content, images, func(event aicli.Event) {
				a.post(func() { a.aiCLIEvent(run, reply, event) })
			})
			a.post(func() { a.aiCLIDone(run, err) })
		}()
	}
	if cs != nil {
		prompt(cs)
		return
	}
	state.status = locales.AiCLIStarting(agent.Name)
	found := a.aiCLIFound(agent, cli.Path)
	cs = &aiCLISession{key: key, agent: agent}
	a.aiCLISet(chat, cs)
	go func() {
		err := cs.start(ctx, agent, found, model, system, a.aiCLITool(cs))
		a.post(func() {
			if a.ai.cli[chat] != cs {
				cs.close()
				return
			}
			if err != nil {
				a.aiCLIClose(chat)
				if !current() {
					return
				}
				a.aiFinish(run, aiCLIError(err), true)
				return
			}
			if !current() || state.run != run {
				return
			}
			prompt(cs)
		})
	}()
}

// aiCLIFound is where the tool's program is: the settings' path, else
// found on PATH by the tool's start.
func (a *App) aiCLIFound(agent aicli.Agent, path string) aicli.Found {
	return aicli.Found{Agent: agent, Path: strings.TrimSpace(path)}
}

// start starts the tool, with its MCP server, in a folder of its own.
func (cs *aiCLISession) start(ctx context.Context, agent aicli.Agent, found aicli.Found, model, system string, handler mcp.Handler) error {
	return cs.startTools(ctx, agent, found, model, system, []mcp.Tool{aiCLIRunCommand}, handler)
}

// startTools is start with the MCP server's tools.
func (cs *aiCLISession) startTools(ctx context.Context, agent aicli.Agent, found aicli.Found, model, system string, tools []mcp.Tool, handler mcp.Handler) error {
	dir, err := os.MkdirTemp("", "finallyshell-ai-")
	if err != nil {
		return err
	}
	cs.mu.Lock()
	cs.dir = dir
	cs.mu.Unlock()
	server, err := mcp.Listen(tools, handler)
	if err != nil {
		return err
	}
	cs.mu.Lock()
	cs.server = server
	closed := cs.closed
	cs.mu.Unlock()
	if closed {
		server.Close()
		return context.Canceled
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command, args, env := server.Command(exe)
	path := found.Path
	session, err := aicliStart(ctx, aicli.Options{Agent: agent, Path: path, Model: model, SystemPrompt: system, Dir: dir,
		MCP: aicli.MCPServer{Name: "finallyshell", Command: command, Args: args, Env: env}})
	if err != nil {
		return err
	}
	cs.mu.Lock()
	cs.session = session
	closed = cs.closed
	cs.mu.Unlock()
	if closed {
		session.Close()
		return context.Canceled
	}
	return nil
}

// aicliStart starts a tool's session: tests give a fake one.
var aicliStart = aicli.Start

// aiCLIRunCommand is run_command as the MCP server offers it.
var aiCLIRunCommand = mcp.Tool{Name: ai.RunCommandTool.Function.Name, Description: ai.RunCommandTool.Function.Description,
	InputSchema: ai.RunCommandTool.Function.Parameters}

// aiCLITool runs the tool's run_command calls: each is a command card of
// the question cs answers, its result the card's once it finishes.
func (a *App) aiCLITool(cs *aiCLISession) mcp.Handler {
	return func(ctx context.Context, name string, args json.RawMessage) mcp.Result {
		if name != aiCLIRunCommand.Name {
			return mcp.Result{Text: "Unknown tool " + name + ".", IsError: true}
		}
		reply := make(chan string, 1)
		a.post(func() {
			run := cs.run
			if run == nil || !a.aiRunCurrent(run) {
				reply <- "The user stopped the conversation's question; do not go on."
				return
			}
			if run.server == nil {
				reply <- "There is no connected server to run commands on: answer with advice alone."
				return
			}
			a.aiCLICard(run, args, reply)
		})
		select {
		case text := <-reply:
			return mcp.Result{Text: text}
		case <-ctx.Done():
			return mcp.Result{Text: "Stopped.", IsError: true}
		}
	}
}

// aiCLICard makes the tool's call a command card of run, as the API's
// are, its result going to reply once it finishes.
func (a *App) aiCLICard(run *aiRun, args json.RawMessage, reply chan<- string) {
	// The reply so far stays above the card; what the tool says next
	// goes below it.
	if run.cliReply != nil && run.cliReply.Text == "" {
		run.chat.removeMessage(run.cliReply)
	}
	run.cliReply = nil
	run.state.activeReply = nil
	call := ai.ToolCall{ID: "cli", Type: "function", Function: ai.FunctionCall{Name: aiCLIRunCommand.Name, Arguments: string(args)}}
	before := len(run.cards)
	a.aiCommands(run, []ai.ToolCall{call})
	for _, card := range run.cards[before:] {
		card.cliReply = reply
	}
	run.steps++
	if run.steps > aiMaxSteps {
		for _, card := range run.cards[before:] {
			card.Status, card.err = aiCmdFailed, locales.DesktopAITooManySteps(strconv.Itoa(aiMaxSteps))
		}
	}
	a.aiSaveChats()
	a.aiNext(run)
}

// aiCLIReply starts the reply bubble the tool's text streams into.
func (a *App) aiCLIReply(run *aiRun) *desktopAIMessage {
	reply := &desktopAIMessage{Role: "assistant", Model: run.client.Model, private: true}
	run.chat.Messages = append(run.chat.Messages, reply)
	run.state.activeReply = reply
	run.cliReply = reply
	return reply
}

// aiCLIEvent shows what the tool tells as it replies.
func (a *App) aiCLIEvent(run *aiRun, _ *desktopAIMessage, event aicli.Event) {
	if !a.aiRunCurrent(run) {
		return
	}
	switch event.Kind {
	case aicli.EventText:
		reply := run.cliReply
		if reply == nil {
			reply = a.aiCLIReply(run)
		}
		reply.Text += event.Text
		if run.state.scroll.Y >= run.state.scroll.MaxY-8 {
			run.state.scroll.Y = math.MaxFloat32
		}
	case aicli.EventRefused:
		run.state.status = locales.AiCLIRefused(event.Text)
	}
}

// aiCLIDone ends run once the tool finished its turn, err telling why it
// failed.
func (a *App) aiCLIDone(run *aiRun, err error) {
	if cs := run.cliSession; cs != nil && cs.run == run {
		cs.run = nil
		// A tool that failed may be in any state: the next question starts
		// a new one.
		if err != nil && a.ai.cli[run.chat] == cs {
			a.aiCLIClose(run.chat)
		}
	}
	if !a.aiRunCurrent(run) {
		return
	}
	if reply := run.cliReply; reply != nil {
		reply.private = run.private
		if reply.Text == "" {
			run.chat.removeMessage(reply)
		}
	}
	run.cliReply = nil
	// Commands still waiting when the tool gave up on them.
	for _, card := range run.cards {
		if !card.Status.finished() {
			card.Status = aiCmdRefused
		}
	}
	run.cards = run.cards[:0]
	switch {
	case err != nil && run.ctx.Err() == nil:
		a.aiFinish(run, aiCLIError(err), true)
	case err != nil:
		a.aiFinish(run, locales.DesktopAIStopped(), false)
	default:
		a.aiFinish(run, "", false)
	}
}

// aiCLIError says why the tool failed, in the user's language where it
// is one the app knows.
func aiCLIError(err error) string {
	if errors.Is(err, aicli.ErrNotLoggedIn) {
		return locales.AiCLINotLoggedIn() + "\n" + err.Error()
	}
	if errors.Is(err, aicli.ErrNoImages) {
		return locales.DesktopAIAttachNoVision() + "\n" + err.Error()
	}
	return locales.AiCLIFailed() + "\n" + err.Error()
}

// aiCLISet keeps cs as chat's tool.
func (a *App) aiCLISet(chat *desktopAIChat, cs *aiCLISession) {
	if a.ai.cli == nil {
		a.ai.cli = map[*desktopAIChat]*aiCLISession{}
	}
	a.ai.cli[chat] = cs
}

// aiCLIClose stops chat's tool.
func (a *App) aiCLIClose(chat *desktopAIChat) {
	if cs := a.ai.cli[chat]; cs != nil {
		delete(a.ai.cli, chat)
		go cs.close()
	}
}

// aiCLICloseAll stops every conversation's tool, as the settings changed
// or the app quits.
func (a *App) aiCLICloseAll() {
	for chat := range a.ai.cli {
		a.aiCLIClose(chat)
	}
}

// aiCLIHistory is the conversation so far as text, for a tool starting in
// the middle of it: the questions and the replies, the commands' cards
// shortened, the summary of what was compacted first.
func aiCLIHistory(chat *desktopAIChat) string {
	var b strings.Builder
	if chat.Summary != "" {
		b.WriteString("[Summary of the earlier conversation]\n" + chat.Summary + "\n\n")
	}
	for _, message := range chat.Messages {
		if message.Compacted || message.partial {
			continue
		}
		switch message.Role {
		case "user":
			b.WriteString("User: " + message.Text + aiAttachSummary(message.Attachments) + "\n")
		case "assistant":
			b.WriteString("Assistant: " + message.Text + "\n")
		case "command":
			b.WriteString("Ran: " + message.Text + "\n")
		}
	}
	text := b.String()
	if cut := len(text) - aiCLIHistoryLimit; cut > 0 { // the newest kept
		for cut < len(text) && !utf8.RuneStart(text[cut]) {
			cut++
		}
		text = text[cut:]
	}
	return text
}

// aiCLIHistoryLimit is how much of the conversation a tool starting in
// its middle gets, in bytes, the newest kept.
const aiCLIHistoryLimit = 48 << 10

// aiNextCLI is aiNext for a tool's run: the finished commands' results go
// back to the tool, which goes on by itself; then the next command runs,
// or waits for the user.
func (a *App) aiNextCLI(run *aiRun) {
	state := run.state
	run.cards = slices.DeleteFunc(run.cards, func(card *desktopAIMessage) bool {
		if !card.Status.finished() {
			return false
		}
		if card.cliReply != nil {
			card.cliReply <- card.toolResult()
			card.cliReply = nil
		}
		return true
	})
	for _, card := range run.cards {
		switch card.Status {
		case aiCmdWaiting:
			state.status, state.failed = locales.DesktopAICmdWaiting(), false
			return
		case aiCmdQueued:
			a.aiExec(run, card)
			return
		case aiCmdRunning:
			return
		}
	}
	state.status, state.failed = locales.DesktopAIReceiving(), false
}

// aiCLIOneShot asks the tool one question with no tools, as the
// terminal's command generator does, and returns its reply: the tool
// starts and stops for it. It blocks: call it off the UI thread.
func aiCLIOneShot(ctx context.Context, agent aicli.Agent, path, model, system, question string) (string, error) {
	cs := &aiCLISession{agent: agent}
	defer cs.close()
	noTools := func(context.Context, string, json.RawMessage) mcp.Result {
		return mcp.Result{Text: "No tools.", IsError: true}
	}
	if err := cs.startTools(ctx, agent, aicli.Found{Agent: agent, Path: strings.TrimSpace(path)}, model, system, nil, noTools); err != nil {
		return "", err
	}
	var reply strings.Builder
	err := cs.session.Prompt(ctx, question, nil, func(event aicli.Event) {
		if event.Kind == aicli.EventText {
			reply.WriteString(event.Text)
		}
	})
	return reply.String(), err
}

// aiCLIQuit stops every conversation's tool as the app quits, waiting a
// little for them: none is left running after the app.
func (a *App) aiCLIQuit() {
	var wg sync.WaitGroup
	for chat, cs := range a.ai.cli {
		delete(a.ai.cli, chat)
		wg.Go(cs.close)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}
