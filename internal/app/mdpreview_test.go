package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

const previewDoc = "# Deploy notes\n\nRun the [script](https://example.com/run) first.\n\n```go\nfmt.Println(\"ready\")\n```\n\n![logo](img/logo.png)\n"

func TestMarkdownPreview(t *testing.T) {
	f := newEditorFixture(t)
	a := f.a
	os.Mkdir(filepath.Join(f.dir, "img"), 0o755)
	var logo bytes.Buffer
	png.Encode(&logo, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	os.WriteFile(filepath.Join(f.dir, "img", "logo.png"), logo.Bytes(), 0o644)
	os.WriteFile(filepath.Join(f.dir, "notes.md"), []byte(previewDoc), 0o644)

	a.openRemoteFile(f.s, path.Join(f.remote, "notes.md"))
	tab := f.tab(t, "notes.md")
	w := f.window(t)
	w.Frame()

	// Split by default: the text, its preview, and the code block's Copy.
	split := tab.md
	if split == nil || split.mode != mdSplit {
		t.Fatalf("not split: %+v", split)
	}
	saveShot(t, w, "editor-markdown-split.png")
	for _, want := range []string{"Deploy notes", "Copy", "Markdown"} {
		if !w.HasText(want) {
			t.Fatalf("missing %q; texts %q", want, w.Texts())
		}
	}
	if err := w.Click("Copy"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if got := w.Clipboard(); got != "fmt.Println(\"ready\")\n" {
		t.Errorf("copied %q", got)
	}
	if err := w.Click("script"); err != nil {
		t.Fatal(err)
	}
	if urls := w.OpenedURLs(); len(urls) != 1 || urls[0] != "https://example.com/run" {
		t.Errorf("opened %q", urls)
	}

	// The preview follows the edits (the click on the link took the
	// keyboard: give it back to the text).
	a.fe.refocus = true
	w.Frame()
	w.Key(ui.Cmd, ui.KeyHome)
	w.Type("## Fresh heading\n")
	w.Frame()
	if !w.HasText("Fresh heading") {
		t.Fatalf("preview did not follow; texts %q", w.Texts())
	}

	// The image loads from the server, by its relative path.
	if img, err := tab.md.options.LoadImage("img/logo.png"); err != nil || img == nil {
		t.Errorf("image: %v", err)
	}
	if _, err := tab.md.options.LoadImage("https://example.com/x.png"); err == nil {
		t.Error("loaded a web image")
	}

	// The mode buttons: the preview only, then the editor only.
	mode := func(label string) {
		t.Helper()
		info, ok := w.Access(label)
		if !ok {
			t.Fatalf("no %q button", label)
		}
		w.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
		w.Frame()
	}
	mode(locales.EditorMdPreviewOnly(previewShortcut()))
	if tab.md.mode != mdPreviewOnly || !w.HasText("Deploy notes") {
		t.Fatalf("preview only: %d; texts %q", tab.md.mode, w.Texts())
	}
	saveShot(t, w, "editor-markdown-preview.png")
	mode(locales.EditorMdEditorOnly())
	if tab.md.mode != mdEditorOnly || w.HasText("Copy") {
		t.Fatalf("editor only: %d; texts %q", tab.md.mode, w.Texts())
	}

	// Cmd+Shift+V goes to the preview and back to the mode before it.
	w.Key(ui.Cmd|ui.Shift, ui.KeyV)
	w.Frame()
	if tab.md.mode != mdPreviewOnly {
		t.Fatalf("shortcut: %d", tab.md.mode)
	}
	w.Key(ui.Cmd|ui.Shift, ui.KeyV)
	w.Frame()
	if tab.md.mode != mdEditorOnly || strings.Count(tab.code.Buffer.String(), "Fresh heading") != 1 {
		t.Fatalf("shortcut back: %d; text %q", tab.md.mode, tab.code.Buffer.String())
	}

	// Find from the preview only brings the editor back.
	w.Key(ui.Cmd|ui.Shift, ui.KeyV)
	w.Frame()
	mode(locales.Find())
	if tab.md.mode != mdSplit {
		t.Fatalf("find kept the preview only: %d", tab.md.mode)
	}

	// Files opened next start in the mode chosen last; other files have
	// no buttons.
	if a.mdMode != mdSplit {
		t.Errorf("remembered %d", a.mdMode)
	}
	a.openRemoteFile(f.s, path.Join(f.remote, "app.yaml"))
	f.tab(t, "app.yaml")
	w.Frame()
	if _, ok := w.Access(locales.EditorMdSplit()); ok {
		t.Error("mode buttons on a YAML file")
	}
}

func TestFileEditorLanguageMenu(t *testing.T) {
	f := newEditorFixture(t)
	f.a.openRemoteFile(f.s, path.Join(f.remote, "app.yaml"))
	tab := f.tab(t, "app.yaml")
	w := f.window(t)
	if err := w.Click("YAML"); err != nil {
		t.Fatal(err)
	}
	if err := w.ChooseMenuItem("PowerShell"); err != nil {
		t.Fatalf("%v; menu %q", err, w.Menu())
	}
	w.Frame()
	if l := tab.code.Buffer.Language(); l != powershellCodeLanguage || !w.HasText("PowerShell") {
		t.Fatalf("language %v", l)
	}
	if err := w.Click("PowerShell"); err != nil {
		t.Fatal(err)
	}
	if err := w.ChooseMenuItem(locales.EditorPlainText()); err != nil {
		t.Fatal(err)
	}
	if tab.code.Buffer.Language() != nil {
		t.Fatal("plain text kept a language")
	}
}

func TestCodeEditorMarkdownPreview(t *testing.T) {
	a, platform := testApp(t)
	a.openCodeEditor(CodeEditorSpec{
		Files: []CodeEditorFile{
			{Path: "/srv/app/README.md", Content: previewDoc, Loaded: true},
			{Path: "/srv/app/Main.java", Content: "public class Main {\n  // entry\n  public static void main(String[] args) {\n    System.out.println(\"hi\");\n  }\n}\n", Loaded: true},
		},
	})
	var window *codeEditorWindow
	for _, item := range a.codeEditors {
		window = item
	}
	if window == nil {
		t.Fatal("code editor did not open")
	}
	tt := platform.show(t, window.kind)
	tt.SetDark(true)
	tt.Frame()
	saveShot(t, tt, "code-editor-markdown-dark.png")
	wantTexts(t, tt, "Deploy notes", "Copy", locales.EditorMdSplit())
	doc := window.active
	if doc.tab.md == nil || doc.tab.md.mode != mdSplit {
		t.Fatalf("not split: %+v", doc.tab.md)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyV)
	tt.Frame()
	if doc.tab.md.mode != mdPreviewOnly {
		t.Fatalf("shortcut: %d", doc.tab.md.mode)
	}
	clickButton(t, tt, "Main.java")
	tt.Frame()
	saveShot(t, tt, "code-editor-java-dark.png")
	if _, ok := tt.Access(locales.EditorMdSplit()); ok || !tt.HasText("Java") {
		t.Fatalf("java: texts %q", tt.Texts())
	}
}
