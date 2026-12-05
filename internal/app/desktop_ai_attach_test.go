package app

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
	"weak"

	"net/http"
	"net/http/httptest"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
	"golang.org/x/text/encoding/simplifiedchinese"

	"finallyshell/internal/ai"
	"finallyshell/internal/config"
	"finallyshell/internal/remotefs"
	"finallyshell/internal/sshtest"
	"finallyshell/locales"
)

func aiTestPNG(t *testing.T, w, h int, noise bool) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{uint8(x), uint8(y), 200, 255}
			if noise {
				c = color.RGBA{uint8(rand.IntN(256)), uint8(rand.IntN(256)), uint8(rand.IntN(256)), 255}
			}
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func aiTestRead(t *testing.T, data []byte) aiAttachData {
	t.Helper()
	got, err := aiAttachRead(int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestAIAttachRead checks what is sent of each kind of file: an image as
// it is, or smaller; a text, UTF-8 or GB18030, its start when long; of
// any other file nothing.
func TestAIAttachRead(t *testing.T) {
	small := aiTestPNG(t, 4, 3, false)
	got := aiTestRead(t, small)
	if got.kind != aiAttachImage || got.image == nil || got.image.MIME != "image/png" || !bytes.Equal(got.image.Data, small) || got.thumb == nil {
		t.Fatalf("small PNG: %+v", got)
	}

	large := aiTestPNG(t, 3000, 1200, true)
	got = aiTestRead(t, large)
	if got.kind != aiAttachImage || got.image.MIME != "image/jpeg" || len(got.image.Data) > aiAttachImageSend {
		t.Fatalf("large PNG: %s, %d bytes", got.image.MIME, len(got.image.Data))
	}
	if config, _, err := goimage.DecodeConfig(bytes.NewReader(got.image.Data)); err != nil || max(config.Width, config.Height) > aiAttachImageSide || config.Width <= config.Height {
		t.Fatalf("large PNG made %dx%d: %v", config.Width, config.Height, err)
	}

	var bitmap bytes.Buffer
	bmp.Encode(&bitmap, goimage.NewRGBA(goimage.Rect(0, 0, 8, 8)))
	if got = aiTestRead(t, bitmap.Bytes()); got.kind != aiAttachImage || got.image.MIME != "image/jpeg" {
		t.Fatalf("BMP: %+v", got)
	}
	if _, err := aiAttachRead(aiAttachImageMax+1, bytes.NewReader(small)); err != errAttachTooLarge {
		t.Fatalf("an image too large: %v", err)
	}

	if got = aiTestRead(t, []byte("server {\n\tlisten 80;\n}\n中文\n")); got.kind != aiAttachText || got.text != "server {\n\tlisten 80;\n}\n中文\n" || got.truncated {
		t.Fatalf("UTF-8 text: %+v", got)
	}
	gbk, _ := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("错误日志：磁盘已满\n"))
	if got = aiTestRead(t, gbk); got.kind != aiAttachText || got.text != "错误日志：磁盘已满\n" {
		t.Fatalf("GB18030 text: %q", got.text)
	}
	long := strings.Repeat("中", aiAttachTextMax)
	if got = aiTestRead(t, []byte(long)); !got.truncated || !utf8.ValidString(got.text) || len(got.text) > aiAttachTextMax || !strings.HasPrefix(long, got.text) {
		t.Fatalf("long text: truncated %v, %d bytes", got.truncated, len(got.text))
	}
	if got = aiTestRead(t, nil); got.kind != aiAttachText || got.text != "" {
		t.Fatalf("empty file: %+v", got)
	}

	zip := append([]byte("PK\x03\x04"), make([]byte, 100)...)
	if got = aiTestRead(t, zip); got.kind != aiAttachBinary || got.mime != "application/zip" || got.text != "" {
		t.Fatalf("zip: %+v", got)
	}
}

// TestAIAttachPrompt checks that the model is told where each file is,
// this computer or a server, gets the texts fenced and masked and the
// images apart, and that the history names them only.
func TestAIAttachPrompt(t *testing.T) {
	here, other := &Session{}, &Session{}
	image := &ai.Image{MIME: "image/png", Data: []byte("png")}
	key := "artificial-provider-key"
	list := []*aiAttachment{
		{Kind: aiAttachImage, Name: "image-1.png", Size: 3, image: image},
		{Kind: aiAttachText, Name: "nginx.conf", Path: `C:\Users\me\nginx.conf`, Size: 40, text: "```\nkey " + key + "\n"},
		{Kind: aiAttachText, Name: "app.log", Path: "/var/log/app.log", Server: "web-1", session: here, Size: 9, text: "log line\n", Truncated: true},
		{Kind: aiAttachText, Name: "db.conf", Path: "/etc/db.conf", Server: "db-1", session: other, Size: 5, text: "x=1\n"},
		{Kind: aiAttachBinary, Name: "app.tar.gz", Path: "/home/me/app.tar.gz", Size: 2048, MIME: "application/x-gzip", Uploaded: "/tmp/finallyshell-ai/app.tar.gz"},
		{Kind: aiAttachImage, Name: "old.png", Path: "/home/me/old.png"}, // read from the saved history: no data
	}
	text, images := aiAttachPrompt(ai.Client{Key: key}, here, list)
	if len(images) != 1 || images[0].MIME != "image/png" {
		t.Fatalf("images = %v", images)
	}
	for _, want := range []string{
		"1. image-1.png, pasted from the clipboard of this computer, 3 B: an image, attached.",
		`2. C:\Users\me\nginx.conf, on this computer (not on the server), 40 B, text:` + "\n````\n```\nkey [redacted]\n````\n",
		"3. /var/log/app.log, on the server you work on, 9 B, text; its start:\n```\nlog line\n```\n",
		`4. /etc/db.conf, on another server, "db-1", not the one you work on`,
		"5. /home/me/app.tar.gz, on this computer (not on the server), 2.0 KB; uploaded to the server at /tmp/finallyshell-ai/app.tar.gz: a binary file (application/x-gzip); its content is not included.",
		"6. /home/me/old.png, on this computer (not on the server): its content is not available any more.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, key) {
		t.Error("the prompt shows the key")
	}
	if !aiAttachKey(list, key) || aiAttachKey(list, "") || aiAttachKey(list, "absent") {
		t.Error("aiAttachKey")
	}
	summary := aiAttachSummary(list)
	if strings.Contains(summary, "log line") || !strings.Contains(summary, "/var/log/app.log (on server web-1)") || !strings.Contains(summary, `C:\Users\me\nginx.conf (on this computer)`) || !strings.Contains(summary, "uploaded to /tmp/finallyshell-ai/app.tar.gz") {
		t.Errorf("summary = %q", summary)
	}
	if text, images := aiAttachPrompt(ai.Client{}, here, nil); text != "" || images != nil {
		t.Error("a prompt for no attachments")
	}
}

// TestAIUpload checks that files go into a folder only the user reads,
// a name taken getting another.
func TestAIUpload(t *testing.T) {
	home := t.TempDir()
	server := sshtest.StartSFTP(t, sshtest.RemotePath(home))
	sc, err := remotefs.NewClient(server.Dial(t))
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	dir := filepath.Join(home, "uploads")
	open := func(text string) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }
	}
	first, err := aiUpload(sc, sshtest.RemotePath(dir), "a.txt", open("one"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := aiUpload(sc, sshtest.RemotePath(dir), "a.txt", open("two"))
	if err != nil {
		t.Fatal(err)
	}
	if first != sshtest.RemotePath(dir)+"/a.txt" || second != sshtest.RemotePath(dir)+"/a-1.txt" {
		t.Fatalf("uploaded to %s and %s", first, second)
	}
	for name, want := range map[string]string{"a.txt": "one", "a-1.txt": "two"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Errorf("%s = %q: %v", name, data, err)
		}
	}
	if info, err := os.Stat(dir); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("folder: %v, %v", info.Mode(), err)
	}
}

// TestDesktopAIAttachments pastes a screenshot and a copied file and
// drops another into the assistant, and checks that the model gets the
// image and the text, each said to be on this computer, and that the
// saved history keeps their names only.
func TestDesktopAIAttachments(t *testing.T) {
	a, platform, tester, session := desktopTestApp(t)
	var calls atomic.Int32
	bodies := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		bodies <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Seen.\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	a.settings.AI = &config.AISettings{Endpoint: server.URL + "/v1", Model: "demo"}
	window := a.desktopOpen(session, appAI, nil)
	state := window.state.(*desktopAIState)
	platform.until(t, "history loaded", func() bool { return a.ai.loaded })
	state.attach = false
	platform.until(t, "provider ready", func() bool {
		tester.Frame()
		return a.ai.ready
	})
	tester.Frame()

	shot := aiTestPNG(t, 6, 4, false)
	tester.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, shot))))
	state.focusInput = true
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyV)
	tester.Frame()

	dir := t.TempDir()
	conf := filepath.Join(dir, "nginx.conf")
	os.WriteFile(conf, []byte("server_name example.org;\n"), 0o644)
	files, err := transfer.FileData(conf)
	if err != nil {
		t.Fatal(err)
	}
	tester.SetClipboardData(files)
	tester.Key(ui.Cmd, ui.KeyV)
	tester.Frame()

	logFile := filepath.Join(dir, "error.log")
	os.WriteFile(logFile, []byte("upstream timed out\n"), 0o644)
	r, ok := tester.Find(locales.DesktopAIQuestion())
	if !ok {
		t.Fatal("no question field", tester.Texts())
	}
	if !tester.DropFiles(r.X+r.W/2, r.Y+r.H/2, logFile) {
		t.Fatal("the drop was not taken")
	}
	tester.Frame()
	platform.until(t, "attachments read", func() bool { return len(state.attachments) == 3 && !aiAttachBusy(state.attachments) })
	if state.draft != "" {
		t.Fatalf("the paste typed %q", state.draft)
	}
	for _, name := range []string{"image-1.png", "nginx.conf", "error.log"} {
		if !tester.HasText(name) {
			t.Fatalf("no %s chip: %v", name, tester.Texts())
		}
	}
	saveShot(t, tester, "ai-attachments-composer.png")

	state.draft = "what is wrong"
	a.desktopAISend(window, state)
	platform.until(t, "reply", func() bool { return state.cancel == nil })
	body := aiTestBody(t, bodies, state.status)
	for _, want := range []string{
		`"type":"image_url"`,
		"data:image/png;base64," + base64.StdEncoding.EncodeToString(shot),
		"server_name example.org;",
		"upstream timed out",
		"on this computer (not on the server)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the request lacks %q: %s", want, body)
		}
	}
	if len(state.attachments) != 0 {
		t.Error("the attachments stayed after sending")
	}
	tester.Frame()
	if !tester.HasText("nginx.conf") {
		t.Error("the question does not show its attachments")
	}
	saveShot(t, tester, "ai-attachments-sent.png")

	platform.until(t, "history saved", a.ai.disk.idle)
	data, err := os.ReadFile(filepath.Join(config.Dir(), "chats.json"))
	if err != nil || !strings.Contains(string(data), "nginx.conf") || strings.Contains(string(data), "server_name") || strings.Contains(string(data), base64.StdEncoding.EncodeToString(shot)) {
		t.Fatalf("history = %s: %v", data, err)
	}

	// The next question gets their names, not their contents again.
	state.draft = "and now?"
	a.desktopAISend(window, state)
	platform.until(t, "second reply", func() bool { return state.cancel == nil })
	body = aiTestBody(t, bodies, state.status)
	if strings.Contains(body, "image_url") || strings.Contains(body, "server_name") || !strings.Contains(body, "[Attached then, not repeated:") {
		t.Errorf("the follow-up: %s", body)
	}

	// Only an image: Enter sends it, with a question of its own.
	tester.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, shot))))
	state.focusInput = true
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyV)
	platform.until(t, "image read", func() bool { return len(state.attachments) == 1 && !aiAttachBusy(state.attachments) })
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	platform.until(t, "third reply", func() bool { return state.cancel == nil && calls.Load() == 3 })
	body = aiTestBody(t, bodies, state.status)
	if !strings.Contains(body, "image_url") || !strings.Contains(body, locales.DesktopAIAttachQuestion()) {
		t.Errorf("an image alone: %s", body)
	}
}

// TestDesktopAIAttachServerFile pastes a file copied in the desktop's file
// manager: it is read from the server, and said to be there.
func TestDesktopAIAttachServerFile(t *testing.T) {
	a, platform, tester, session := desktopTestApp(t)
	aiTestConfigured(a, platform)
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "app.log"), []byte("disk full at 03:00\n"), 0o644)
	server := sshtest.StartSFTP(t, sshtest.RemotePath(home))
	session.client = server.Dial(t)
	session.Host.NoMonitor = true
	var err error
	if session.sftp, err = remotefs.NewClient(session.client); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.sftp.Close() })
	window := a.desktopOpen(session, appAI, nil)
	state := window.state.(*desktopAIState)
	platform.until(t, "provider ready", func() bool {
		tester.Frame()
		return a.ai.ready
	})
	remote := sshtest.RemotePath(filepath.Join(home, "app.log"))
	desktopFilesClip = &desktopFilesClipboard{owner: weak.Make(a), s: session, paths: []string{remote}, text: remote}
	t.Cleanup(func() { desktopFilesClip = nil })
	tester.SetClipboard(remote)
	state.focusInput = true
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyV)
	platform.until(t, "server file read", func() bool { return len(state.attachments) == 1 && !aiAttachBusy(state.attachments) })
	att := state.attachments[0]
	if state.draft != "" || att.Server != session.label() || att.Path != remote || att.text != "disk full at 03:00\n" || att.Size != 19 {
		t.Fatalf("draft %q, attachment %+v", state.draft, att)
	}
	tester.Frame()
	if !tester.HasText(locales.DesktopAIAttachServer(session.label()) + " · 19 B") {
		t.Errorf("the chip does not say the file is on the server: %v", tester.Texts())
	}
	text, _ := aiAttachPrompt(ai.Client{}, session, state.attachments)
	if !strings.Contains(text, remote+", on the server you work on") {
		t.Errorf("prompt: %s", text)
	}
	// A path copied as text elsewhere is typed as it is.
	desktopFilesClip = nil
	tester.SetClipboard("/etc/hosts")
	tester.Key(ui.Cmd, ui.KeyV)
	tester.Frame()
	if state.draft != "/etc/hosts" || len(state.attachments) != 1 {
		t.Errorf("a text paste: draft %q, %d attachments", state.draft, len(state.attachments))
	}
}
