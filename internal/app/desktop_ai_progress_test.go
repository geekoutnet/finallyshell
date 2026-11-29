package app

import (
	"context"
	"testing"

	"finallyshell/internal/aicli"
	"finallyshell/locales"
)

func TestDesktopAICLIProgress(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, platform, tester, session := desktopTestApp(t)
			platform.SetLocale(lang)
			aiTestConfigured(a, platform)
			window := a.desktopOpen(session, appAI, nil)
			state := window.state.(*desktopAIState)
			platform.until(t, "AI ready", func() bool { return a.ai.ready && a.ai.loaded })

			exit := 0
			result := make(chan string, 1)
			card := &desktopAIMessage{Role: "command", Text: "df -h", Status: aiCmdWaiting, cliReply: result}
			chat := &desktopAIChat{Messages: []*desktopAIMessage{{Role: "user", Text: "Check disk space"}, card}}
			state.chat = chat
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			state.cancel = cancel
			run := &aiRun{window: window, state: state, chat: chat, ctx: ctx, cli: true, steps: 1, cards: []*desktopAIMessage{card}}
			state.run = run
			a.aiNext(run)
			tester.Frame()
			if !tester.HasText(locales.DesktopAICmdWaiting()) || tester.HasText(locales.DesktopAIReceiving()) || tester.HasText(locales.DesktopAIRunningCommand()) {
				t.Fatalf("approval state: %q", tester.Texts())
			}

			card.Status, state.status = aiCmdRunning, locales.DesktopAICmdRunning()
			tester.Frame()
			if !tester.HasText(locales.DesktopAIRunningCommand()) || tester.HasText(locales.DesktopAICmdWaiting()) {
				t.Fatalf("running command: %q", tester.Texts())
			}

			card.Status, card.Exit = aiCmdDone, &exit
			a.aiNext(run)
			wait, generating := "Waiting for the model to continue…", "Generating a reply…"
			if lang == "zh-Hans" {
				wait, generating = "正在等待模型继续回复……", "正在生成回复……"
			}
			tester.Frame()
			if state.activeReply != nil || !tester.HasText(wait) || tester.HasText(generating) {
				t.Fatalf("after command: %q", tester.Texts())
			}
			saveShot(t, tester, "ai-progress-"+lang+".png")

			a.desktopAIOpenChat(window, nil)
			tester.Frame()
			if tester.HasText(wait) {
				t.Fatal("the new conversation shows another conversation's progress")
			}
			a.desktopAIOpenChat(window, chat)
			tester.Frame()
			if !tester.HasText(wait) {
				t.Fatal("progress was lost when returning to the conversation")
			}
			a.aiCLIEvent(run, nil, aicli.Event{Kind: aicli.EventText, Text: "Disk space is available."})
			tester.Frame()
			if !tester.HasText("Disk space is available.") || !tester.HasText(generating) || tester.HasText(wait) {
				t.Fatalf("streaming: %q", tester.Texts())
			}
			a.desktopAIStop(state)
			tester.Frame()
			if tester.HasText(wait) || tester.HasText(generating) || !tester.HasText(locales.DesktopAIStopped()) {
				t.Fatalf("stopped: %q", tester.Texts())
			}
		})
	}
}
