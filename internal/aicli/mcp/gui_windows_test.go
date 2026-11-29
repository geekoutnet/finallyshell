package mcp

import (
	"debug/pe"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestGUIAppBridge builds the app as its Windows release is, a GUI
// program (-H windowsgui, as mygo build links it), and runs it as the
// bridge the way a coding agent's tool does: with pipes for its stdin and
// stdout, which a GUI program has only as inherited handles.
func TestGUIAppBridge(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the app")
	}
	gotool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	exe := filepath.Join(t.TempDir(), "finallyshell.exe")
	build := exec.Command(gotool, "build", "-ldflags=-H=windowsgui", "-o", exe, "finallyshell")
	build.Dir = filepath.Join("..", "..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	f.Close()
	if !ok || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatalf("not a GUI program: %#v", f.OptionalHeader)
	}

	fk := newFake()
	s := listen(t, fk)
	c := startBridge(t, exe, s, s.Token)
	if v := c.initialize("2025-06-18"); v != "2025-06-18" {
		t.Fatalf("version %s", v)
	}
	if r := c.call(1, "echo", map[string]any{"text": "through the GUI program"}); r.Content[0].Text != "through the GUI program" {
		t.Fatalf("echo: %+v", r)
	}
	if r := c.call(2, "big", map[string]any{"text": "!"}); r.Content[0].Text != fk.bigText+"!" {
		t.Fatalf("big: %d bytes", len(r.Content[0].Text))
	}
	c.in.Close()
	if err := c.wait(); err != nil {
		t.Fatalf("bridge: %v", err)
	}
}
