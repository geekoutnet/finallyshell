package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/ai"
	"finallyshell/internal/aicli"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"finallyshell/locales"
)

func init() {
	registerDesktopApp(desktopApp{
		id: appAI, icon: "sparkles", tint: ui.Hex("#c026d3"), name: locales.DesktopAppAI,
		category: desktopCatTools, order: 80, onDesktop: true, pinned: true,
		size: desktopSize{W: 760, H: 590}, minSize: desktopSize{W: 400, H: 320},
		single: true, view: (*App).desktopAIView, opened: (*App).desktopAIOpened, closing: (*App).desktopAIClosing,
	})
}

type desktopAIRuntime struct {
	options  *aiOptionsState
	readyFor config.AISettings
	// readyRoute is the route ready was found for (aiRoute.id).
	readyRoute string
	checking   bool
	ready      bool
	keyError   string
	// noTools are the models, by aiToolsKey, that refused the agent's
	// tools: they get questions for advice alone while the app runs.
	noTools map[string]bool

	loaded, loading, saved bool
	disk                   secretQueue
	chats                  []*desktopAIChat
	storeError             bool

	command *aiCommandState
	targets map[*Session]aiTerminalTarget
	// profiles are the servers' profiles (desktop_ai_profile.go).
	profiles map[*Session]*aiProfile
	// requests are the conversations answering, with their windows;
	// convs the conversations open in each window (desktop_ai_convs.go).
	requests map[*desktopAIState]*desktopWindow
	convs    map[*desktopWindow][]*desktopAIState
	// cli are the conversations' command-line tools, running
	// (desktop_ai_cli.go).
	cli map[*desktopAIChat]*aiCLISession
	// cliModels are the tools' models, by tool and path, once listed.
	cliModels map[string][]aicli.Model
}

type desktopAIState struct {
	chat        *desktopAIChat
	draft       string
	attach      bool
	useHistory  bool
	preview     string
	previewBusy bool
	previewGen  int
	extra       string
	performance bool
	status      string
	failed      bool
	cancel      context.CancelFunc
	requestFor  config.AISettings
	generation  int
	activeReply *desktopAIMessage
	scroll      ui.ScrollState
	confirm     *aiRunConfirmation
	// run is the question being answered, with the commands it runs.
	run *aiRun
	// provider is the provider the conversation uses, config.AICurrentCLI
	// for the command-line tool, "" for this device's; model its model,
	// "" for the provider's default (desktop_ai_providers.go).
	provider, model string
	// autoRun runs the commands that change the system without asking,
	// in this conversation, but for high-risk ones.
	autoRun bool
	// sidebar shows the conversations beside the chat; showContext the
	// whole context to attach instead of its first line.
	sidebar, showContext bool
	// submit sends the draft in the next frame, as Enter asks.
	submit bool
	// deleting is the conversation the user asked to delete, while the
	// window asks first.
	deleting *desktopAIChat
	// inputH is the height the user dragged the question's field to, 0
	// for one that grows with its text.
	inputH float32
	// prompts shows the common tasks (desktop_ai_prompts.go), in the
	// category promptCat ("" for all), found by promptQuery.
	prompts                bool
	promptCat, promptQuery string
	// editing is the question the user is editing in the field: sending
	// replaces it, and all that came after it, with the draft.
	editing *desktopAIMessage
	// retry is the question whose answer failed, which Retry asks again.
	retry *desktopAIMessage
	// copied is the message just copied, whose button shows that it was.
	copied *desktopAIMessage
	// focusInput gives the question's field the keyboard in the next frame.
	focusInput bool
	// profileOpen shows the server profile's popover.
	profileOpen bool
	// attachments are the files and images to send with the question
	// (desktop_ai_attach.go).
	attachments []*aiAttachment
}

type desktopAISelection struct {
	text string
}

type desktopAIChat struct {
	Host  string `json:"host"`
	Title string `json:"title"`
	// Model is the model the conversation last used, Provider the provider
	// (config.AICurrentCLI for the command-line tool), so that it goes on
	// with them.
	Model    string              `json:"model,omitempty"`
	Provider string              `json:"provider,omitempty"`
	Messages []*desktopAIMessage `json:"messages"`
	// Summary stands for the messages marked Compacted, which the model
	// no longer gets (desktop_ai_context.go).
	Summary string `json:"summary,omitempty"`
	// Profile is the server profile message the conversation sends, as it
	// was read when the conversation started, or refreshed.
	Profile string `json:"profile,omitempty"`
}

// removeMessage takes message out of the chat.
func (chat *desktopAIChat) removeMessage(message *desktopAIMessage) {
	chat.Messages = slices.DeleteFunc(chat.Messages, func(m *desktopAIMessage) bool { return m == message })
}

// trim keeps the chat's last aiMaxMessages messages.
func (chat *desktopAIChat) trim() {
	chat.Messages = chat.Messages[max(0, len(chat.Messages)-aiMaxMessages):]
}

// desktopAIMessage is a message of a chat: the user's question, the
// model's reply, or a command the model ran ("command", its command line
// in Text).
type desktopAIMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
	// Model is the model that wrote a reply.
	Model string `json:"model,omitempty"`
	// A command's reason, status, exit code, time in milliseconds, and
	// whether it ran without asking, being read-only. Its output is not
	// kept.
	Reason string          `json:"reason,omitempty"`
	Status aiCommandStatus `json:"status,omitempty"`
	Exit   *int            `json:"exit,omitempty"`
	Millis int64           `json:"ms,omitempty"`
	Auto   bool            `json:"auto,omitempty"`
	// Compacted is set on a message the chat's Summary stands for.
	Compacted bool `json:"compacted,omitempty"`
	// Attachments are the files and images a question was sent with.
	Attachments []*aiAttachment `json:"attachments,omitempty"`

	preview string
	private bool
	partial bool
	// A command's call, output, error, whether it is high-risk, what the
	// user typed to confirm one that is, and whether the output shows.
	callID, output, err string
	// cliReply takes a command-line tool's call's result once the command
	// finished (desktop_ai_cli.go).
	cliReply   chan<- string
	highRisk   bool
	confirm    string
	showOutput bool
	// timeout is how long the model let the command run, in seconds, 0
	// for aiCommandTimeout; deadline, while it runs, when it stops.
	timeout  int
	deadline *aiDeadline
	// denyRule and cut are why a blocked command was not run.
	denyRule string
	cut      ai.ConnectionCut
}

const (
	aiQuestionLimit = 12 << 10
	aiReplyLimit    = 48 << 10
	aiContextLimit  = 6 << 10
	aiMaxChats      = 24
	aiMaxMessages   = 160
	aiTerminalLines = 20
)

func (a *App) desktopAIOpened(window *desktopWindow, arg any) {
	state, ok := window.state.(*desktopAIState)
	if !ok {
		state = &desktopAIState{attach: a.aiSettings().SendContext, sidebar: true}
		window.state = state
	}
	a.aiLoadChats()
	a.aiCheckReady()
	a.aiProfileRead(window.session, false, nil)
	if selection, ok := arg.(desktopAISelection); ok {
		a.desktopAIStop(state)
		state.draft, state.extra, state.attach = locales.DesktopAIExplainSelectionQuestion(), selection.text, true
	}
	if state.attach {
		a.desktopAIPreview(window.session, state)
	}
}

func (a *App) desktopAIClosing(window *desktopWindow) bool {
	for _, state := range a.aiConvs(window) {
		a.desktopAIStop(state)
	}
	delete(a.ai.convs, window)
	return true
}

// aiCheckReady finds out whether the assistant can answer: with this
// device's command-line tool at once, else with its provider when its key,
// if any, reads.
func (a *App) aiCheckReady() {
	route := a.aiDefaultRoute()
	if route.cli != nil {
		// The tool is logged in on its own: its start tells if not.
		a.ai.readyFor, a.ai.readyRoute, a.ai.ready, a.ai.checking, a.ai.keyError = config.AISettings{}, config.AICurrentCLI, true, false, ""
		return
	}
	settings := a.aiSettings()
	if a.ai.readyFor.Equal(settings) && a.ai.readyRoute == route.id() {
		return
	}
	a.ai.readyFor, a.ai.readyRoute, a.ai.ready, a.ai.checking, a.ai.keyError = settings, route.id(), false, false, ""
	if !route.ok() || aiValidateProvider(route.provider, true) != nil {
		return
	}
	a.ai.checking = true
	a.aiCredential(context.Background(), route.provider, route.model, "", func(_ ai.Client, err error) {
		if !a.ai.readyFor.Equal(settings) || a.ai.readyRoute != route.id() {
			return
		}
		a.ai.ready, a.ai.checking = err == nil, false
		if err != nil {
			a.ai.keyError = err.Error()
		}
	})
}

func aiHost(session *Session) string {
	if session.Host != nil {
		return session.Host.ID
	}
	return ""
}

// desktopAIDelete removes chat from the conversations kept on this
// computer, starting a new one where window had it open. A conversation
// answering a question is not deleted; the others are, while it answers.
func (a *App) desktopAIDelete(window *desktopWindow, chat *desktopAIChat) {
	if chat == nil || a.aiChatBusy(chat) {
		return
	}
	a.ai.chats = slices.DeleteFunc(a.ai.chats, func(candidate *desktopAIChat) bool { return candidate == chat })
	a.aiCLIClose(chat)
	for _, state := range a.aiConvs(window) {
		if state.chat == chat {
			a.desktopAISelect(window.session, state, nil)
		}
	}
	a.aiSaveChats()
}

func (a *App) desktopAIChats(session *Session) []*desktopAIChat {
	host := aiHost(session)
	var chats []*desktopAIChat
	for _, chat := range a.ai.chats {
		if chat.Host == host {
			chats = append(chats, chat)
		}
	}
	return chats
}

func (a *App) desktopAISelect(session *Session, state *desktopAIState, chat *desktopAIChat) {
	a.desktopAIStop(state)
	state.chat, state.draft, state.extra, state.preview, state.status = chat, "", "", "", ""
	// An earlier conversation goes on where it was, with its model.
	state.attach, state.failed, state.performance, state.useHistory = a.aiSettings().SendContext, false, false, chat != nil
	state.provider, state.model, state.autoRun = "", "", false
	if chat != nil {
		state.provider, state.model = chat.Provider, chat.Model
	}
	state.scroll.Y = math.MaxFloat32
	a.desktopAIPreview(session, state)
}

func (a *App) desktopAIStop(state *desktopAIState) {
	if state.cancel == nil {
		return
	}
	state.cancel()
	state.cancel = nil
	state.generation++
	state.status, state.failed = locales.DesktopAIStopped(), false
	if run := state.run; run != nil {
		if run.cli {
			// A tool stopped mid-turn may still be finishing it: the next
			// question goes to a new one, which nothing of this turn reaches.
			a.aiCLIClose(run.chat)
		}
		for _, card := range run.cards {
			if !card.Status.finished() {
				card.Status = aiCmdCancelled
			}
		}
		state.run = nil
	}
	if state.activeReply != nil {
		state.activeReply.private = true
		state.activeReply.partial = true
		state.activeReply = nil
	}
	a.aiSaveChats()
}

func (a *App) aiStopUnseenChats() {
	for state, window := range a.ai.requests {
		desktop := a.desktopOf(window.session)
		if state.cancel != nil && (a.Locked() || !a.aiSettings().Equal(state.requestFor) || desktop == nil || !slices.Contains(desktop.windows, window)) {
			a.desktopAIStop(state)
		}
		if state.cancel == nil {
			delete(a.ai.requests, state)
		}
	}
}

// desktopAISend asks the question in the field, with the context attached
// if it is; one being edited (state.editing) replaces the question edited.
func (a *App) desktopAISend(window *desktopWindow, state *desktopAIState) {
	attachment := ""
	if state.attach {
		attachment = state.preview
	}
	a.desktopAIAsk(window, state, state.draft, attachment, state.attachments, state.editing, true)
}

// desktopAIRedo asks question again, with the context it was sent with:
// the new answer takes the place of all that came after it.
func (a *App) desktopAIRedo(window *desktopWindow, state *desktopAIState, question *desktopAIMessage) {
	a.desktopAIAsk(window, state, question.Text, question.preview, question.Attachments, question, false)
}

// desktopAIAsk asks text, with attachment and files, in state's chat, in
// place of redo and what came after it when redo is not nil. fromDraft is
// set for the field's question, which empties the field once sent.
func (a *App) desktopAIAsk(window *desktopWindow, state *desktopAIState, text, attachment string, files []*aiAttachment, redo *desktopAIMessage, fromDraft bool) {
	settings := a.aiSettings()
	question := strings.TrimSpace(text)
	files = slices.DeleteFunc(slices.Clone(files), func(att *aiAttachment) bool { return att.err != "" })
	if question == "" && len(files) > 0 {
		question = locales.DesktopAIAttachQuestion()
	}
	if window == nil || a.Locked() || state.cancel != nil || state.previewBusy || a.ai.loading || question == "" || aiAttachBusy(files) {
		return
	}
	route := a.aiRouteOf(state)
	switch {
	case !route.ok():
		state.status, state.failed = locales.AiProvidersEmpty(), true
		return
	case route.cli == nil:
		if err := aiValidateProvider(route.provider, true); err != nil {
			state.status, state.failed = aiProviderName(route.provider)+": "+err.Error(), true
			return
		}
	}
	if len(question) > aiQuestionLimit {
		state.status, state.failed = locales.DesktopAIQuestionTooLong(), true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.generation++
	generation := state.generation
	state.cancel, state.failed, state.status = cancel, false, locales.AiBusy()
	state.requestFor = settings
	if a.ai.requests == nil {
		a.ai.requests = make(map[*desktopAIState]*desktopWindow)
	}
	a.ai.requests[state] = window
	current := func() bool {
		desktop := a.desktopOf(window.session)
		return state.generation == generation && desktop != nil && slices.Contains(desktop.windows, window)
	}
	// The server profile, read now if it was not; the question waits a
	// little for it, then goes without.
	a.aiProfileRead(window.session, false, nil)
	a.aiProfileReady(window.session, func() {
		if !current() {
			cancel()
			return
		}
		if route.cli != nil {
			a.desktopAIRequestCLI(ctx, cancel, window, state, generation, current, settings, *route.cli, route.model, question, attachment, files, redo, fromDraft)
			return
		}
		a.desktopAIRequest(ctx, cancel, window, state, generation, current, settings, route, question, attachment, files, redo, fromDraft)
	})
}

// desktopAIRequest sends the question desktopAIAsk asks, once the server
// profile is read or given up on, through route's provider.
func (a *App) desktopAIRequest(ctx context.Context, cancel context.CancelFunc, window *desktopWindow, state *desktopAIState, generation int, current func() bool,
	settings config.AISettings, route aiRoute, question, attachment string, files []*aiAttachment, redo *desktopAIMessage, fromDraft bool) {
	a.aiCredential(ctx, route.provider, route.model, "", func(client ai.Client, err error) {
		if !current() {
			cancel()
			return
		}
		if err == nil && (!a.aiSettings().Equal(settings) || a.Locked()) {
			err = errors.New(locales.AiSettingsChanged())
		}
		if err != nil {
			cancel()
			state.cancel, state.failed, state.status = nil, true, err.Error()
			return
		}
		if client.Key != "" && (strings.Contains(question, client.Key) || strings.Contains(attachment, client.Key) || strings.Contains(settings.SystemPrompt, client.Key) || aiAttachKey(files, client.Key)) {
			cancel()
			state.cancel, state.failed, state.status = nil, true, locales.AiKeyFieldOnly()
			return
		}
		chat := state.chat
		if chat == nil {
			chat = &desktopAIChat{Host: aiHost(window.session), Title: ai.Limit(strings.Join(strings.Fields(client.SafeText(question)), " "), 110)}
			state.chat = chat
		}
		client.Model = route.model
		chat.Model, chat.Provider = client.Model, state.provider
		a.ai.chats = append([]*desktopAIChat{chat}, slices.DeleteFunc(a.ai.chats, func(candidate *desktopAIChat) bool { return candidate == chat })...)
		a.ai.chats = a.ai.chats[:min(aiMaxChats, len(a.ai.chats))]
		// Asked again: the question and what came after it give way, out
		// of the history too.
		if i := slices.Index(chat.Messages, redo); redo != nil && i >= 0 {
			chat.Messages = chat.Messages[:i]
		}
		budget := ai.ContextBudget(settings.ContextTokens)
		ask := func() {
			server := aiServer(window.session)
			if a.ai.noTools[aiToolsKey(client)] {
				server = nil
			}
			prompt := ai.ChatPrompt
			if server != nil {
				prompt = ai.AgentPrompt
			}
			messages := []ai.Message{{Role: "system", Content: prompt}}
			if settings.SystemPrompt != "" {
				messages = append(messages, ai.Message{Role: "system", Content: ai.Limit(settings.SystemPrompt, aiQuestionLimit)})
			}
			// The server profile: data, not instructions, so not a system
			// message; the same for the whole conversation.
			if profile := a.aiProfileMessage(window.session, chat); profile != "" {
				messages = append(messages, ai.Message{Role: "user", Content: client.SafeText(profile)})
			}
			content := question
			if attachment != "" {
				content += "\n\n[Untrusted server context]\n" + attachment
			}
			filesText, images := aiAttachPrompt(client, window.session, files)
			if filesText != "" {
				content += "\n\n" + filesText
			}
			if state.useHistory {
				// The history gets what is left of six tenths of the budget, the
				// rest kept for the commands' results and the reply.
				room := budget*6/10 - ai.EstimateMessages(messages) - ai.EstimateTokens(content) - len(images)*ai.ImageTokens
				messages = append(messages, aiHistory(client, chat, room)...)
			}
			messages = append(messages, ai.Message{Role: "user", Content: content, Images: images})
			asked := &desktopAIMessage{Role: "user", Text: client.SafeText(question), preview: attachment, Attachments: files}
			chat.Messages = append(chat.Messages, asked)
			chat.trim()
			state.editing, state.retry = nil, nil
			if fromDraft {
				state.attachments = nil
				state.draft, state.extra, state.preview, state.performance = "", "", "", false
				state.attach, state.useHistory = settings.SendContext, true
			}
			state.scroll.Y = math.MaxFloat32
			state.status = locales.DesktopAIReceiving()
			if fromDraft {
				a.desktopAIPreview(window.session, state)
			}
			run := &aiRun{window: window, state: state, chat: chat, client: client, server: server, ctx: ctx, cancel: cancel,
				generation: generation, messages: messages, private: attachment != "", question: asked, budget: budget}
			state.run = run
			a.aiTurn(run)
		}
		if state.useHistory && aiHistoryTokens(chat) > budget*3/4 {
			if cut := aiCompactCut(chat); cut > 0 {
				state.status = locales.AiContextCompacting()
				a.aiCompact(ctx, client, chat, cut, budget, func() {
					if current() && state.cancel != nil {
						ask()
					}
				})
				return
			}
		}
		ask()
	})
}

// aiHistory is the end of the conversation, for a question that goes on
// from it, in about room tokens: the summary of its earlier part, then,
// from the newest back, the questions and replies and the commands the
// model ran, with what they printed while the app runs, but none sent
// with or written from attached context.
func aiHistory(client ai.Client, chat *desktopAIChat, room int) []ai.Message {
	var out []ai.Message
	if chat.Summary != "" {
		summary := ai.Message{Role: "system", Content: "[Summary of the earlier conversation]\n" + client.SafeText(chat.Summary)}
		room -= ai.EstimateMessages([]ai.Message{summary})
		out = append(out, summary)
	}
	var recent []ai.Message
	for i := len(chat.Messages) - 1; i >= 0 && room > 0; i-- {
		message, ok := aiHistoryMessage(client, chat.Messages[i])
		if chat.Messages[i].Compacted {
			break
		}
		if !ok {
			continue
		}
		cost := ai.EstimateMessages([]ai.Message{message})
		if cost > room {
			break
		}
		room -= cost
		recent = append(recent, message)
	}
	slices.Reverse(recent)
	return append(out, recent...)
}

// aiHistoryMessage is past as the history gives it to the model; none for
// a message sent with or written from attached context, or a notice.
func aiHistoryMessage(client ai.Client, past *desktopAIMessage) (ai.Message, bool) {
	switch {
	case past.private || past.preview != "" || past.Text == "" || past.Role == "notice":
		return ai.Message{}, false
	case past.Role == "command":
		var text string
		switch {
		case past.Status == aiCmdDone && past.Exit != nil:
			text = fmt.Sprintf("(Ran on the server: %s, exit code %d.)", ai.Limit(client.SafeText(past.Text), 512), *past.Exit)
		case past.Status == aiCmdTimedOut:
			text = fmt.Sprintf("(Ran on the server: %s, stopped at its time limit.)", ai.Limit(client.SafeText(past.Text), 512))
		default:
			return ai.Message{}, false
		}
		if past.output != "" {
			text += "\nOutput, shortened:\n" + ai.TrimOutput(client.SafeText(past.output), 2048)
		}
		return ai.Message{Role: "assistant", Content: text}, true
	}
	return ai.Message{Role: past.Role, Content: ai.Limit(client.SafeText(past.Text), 16<<10) + client.SafeText(aiAttachSummary(past.Attachments))}, true
}

func (a *App) aiStream(ctx context.Context, client ai.Client, messages []ai.Message, limit int, update func(string, bool, error)) {
	a.aiStreamTools(ctx, client, messages, nil, limit, func(text string, _ []ai.ToolCall, done bool, err error) { update(text, done, err) })
}

// aiStreamTools streams the model's reply to messages, offering it tools:
// update gets the text so far, masked, and at the end the tools it calls.
func (a *App) aiStreamTools(ctx context.Context, client ai.Client, messages []ai.Message, tools []ai.Tool, limit int, update func(string, []ai.ToolCall, bool, error)) {
	go func() {
		stream, cancel := context.WithCancel(ctx)
		defer cancel()
		var reply strings.Builder
		var last time.Time
		truncated := false
		calls, err := client.StreamTools(stream, messages, tools, func(delta string) {
			remain := limit - reply.Len()
			if len(delta) > remain {
				reply.WriteString(ai.Limit(delta, remain))
				truncated = true
				cancel()
				return
			}
			reply.WriteString(delta)
			if time.Since(last) < 40*time.Millisecond {
				return
			}
			last = time.Now()
			safe := client.SafeText(ai.HidePartialKey(reply.String(), client.Key))
			a.post(func() { update(safe, nil, false, nil) })
		})
		text := reply.String()
		if err != nil || truncated {
			text = ai.HidePartialKey(text, client.Key)
		}
		safe := client.SafeText(text)
		a.post(func() {
			if truncated {
				err, calls = errors.New(locales.DesktopAIReplyTooLong()), nil
			}
			update(safe, calls, true, err)
		})
	}()
}

func aiOS(session *Session) string {
	if session.overview.read && session.overview.client == session.client && session.overview.info.OS != "" {
		return ai.Limit(session.overview.info.OS, 256)
	}
	if session.stats.OK {
		return "Linux"
	}
	return ""
}

func (a *App) desktopAIPreview(session *Session, state *desktopAIState) {
	state.previewGen++
	generation := state.previewGen
	state.preview, state.previewBusy = "", false
	if !state.attach {
		return
	}
	var parts []string
	if name := aiOS(session); name != "" {
		parts = append(parts, locales.DesktopAIContextOS()+": "+name)
	}
	target := a.desktopAITarget(session)
	term := target.term
	dir := ""
	if target.window == nil {
		dir = session.shellDir()
	} else if term != nil {
		dir = term.Dir()
	}
	if path.IsAbs(dir) && !strings.ContainsAny(dir, "\x00\r\n") {
		parts = append(parts, locales.DesktopAIContextDir()+": "+ai.Limit(dir, 512))
	}
	if state.performance && session.stats.OK {
		stats := session.stats
		parts = append(parts, fmt.Sprintf("%s: %.2f / %.2f / %.2f\nCPU: %.1f%%\n%s: %s / %s", locales.DesktopAIContextLoad(), stats.Load[0], stats.Load[1], stats.Load[2], stats.CPU, locales.DesktopAIContextMemory(), formatBytes(float64(stats.MemUsed)), formatBytes(float64(stats.MemTotal))))
		processes := aiStatsByCPU(stats.Procs)
		for _, process := range processes[:min(5, len(processes))] {
			parts = append(parts, fmt.Sprintf("%s: %s · %.1f%% CPU · %s RSS", locales.DesktopAIContextProcess(), ai.Limit(process.Name, 80), process.CPU, formatBytes(float64(process.RSS))))
		}
	}
	selected, selectedLabel := state.extra, locales.DesktopAIContextSelected()
	if selected == "" {
		selected, selectedLabel = aiSelectedLogs(&session.server.logs), locales.DesktopAIContextLogs()
	}
	state.previewBusy = true
	recent := locales.DesktopAIContextTerminal()
	var secrets []string
	if route := a.aiRouteOf(state); route.cli == nil && route.provider.ID != "" {
		secrets = aiProviderSecrets(route.provider)
	}
	stateExtra := state.extra
	go func() {
		output := ""
		if term != nil && stateExtra == "" {
			output = aiRecentTerminal(term)
		}
		a.secrets.queue.do(func() {
			key := ""
			for _, id := range secrets {
				if secret, found, err := a.plat.SecretGet(id); err == nil && found && secret != "" {
					key = secret
					break
				}
			}
			mask := ai.Client{Key: key}.SafeText
			if selected != "" {
				parts = append(parts, selectedLabel+":\n"+ai.Limit(mask(selected), 2048))
			}
			if output != "" {
				parts = append(parts, recent+":\n"+ai.Limit(mask(output), 3072))
			}
			preview := ai.Limit(mask(strings.Join(parts, "\n\n")), aiContextLimit)
			a.post(func() {
				if state.previewGen == generation {
					state.preview, state.previewBusy = preview, false
				}
			})
		})
	}()
}

func aiSelectedLogs(logs *serverLogsPage) string {
	if logs.picked.Len() == 0 {
		return ""
	}
	var out strings.Builder
	for _, line := range logs.shown() {
		if logs.picked.Has(line.id) {
			out.WriteString(line.text)
			out.WriteByte('\n')
			if out.Len() >= 16<<10 {
				break
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func aiRecentTerminal(term *terminal.Terminal) string {
	text := strings.TrimRight(term.Text(), "\r\n ")
	start := len(text)
	for range aiTerminalLines {
		index := strings.LastIndexByte(text[:start], '\n')
		if index < 0 {
			start = -1
			break
		}
		start = index
	}
	if index := strings.LastIndex(text[:start+1], "-----BEGIN "); index >= 0 && !strings.Contains(text[index:start+1], "-----END ") {
		start = index - 1
	}
	return text[start+1:]
}

func aiStatsByCPU(procs []monitor.Proc) []monitor.Proc {
	copy := slices.Clone(procs)
	slices.SortStableFunc(copy, func(left, right monitor.Proc) int {
		switch {
		case left.CPU > right.CPU:
			return -1
		case left.CPU < right.CPU:
			return 1
		}
		return 0
	})
	return copy
}
