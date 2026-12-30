package app

import (
	"testing"

	"finallyshell/internal/config"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Text copied on Windows ends its lines with CR LF; a paste sends each
// line's end once, however it is pasted.
func TestPasteWindowsLines(t *testing.T) {
	old := pasteGOOS
	pasteGOOS = "windows"
	t.Cleanup(func() { pasteGOOS = old })
	const copied = "docker run \\\r\n  --name web\r\n\r\n\techo 1\r\n"
	a, _ := testApp(t)
	a.settings.RightClick = config.RightClickPaste
	for _, how := range []struct {
		name  string
		paste func(*ui.Tester)
	}{
		{"right click", func(tt *ui.Tester) { tt.RightClickAt(200, 100) }},
		{"Edit menu", func(tt *ui.Tester) { tt.Command("paste") }},
	} {
		for _, mode := range []struct{ name, set, want string }{
			{"plain", "\x1b[?2004l", "docker run \\\r  --name web\r\r\techo 1\r"},
			{"bracketed", "\x1b[?2004h", "\x1b[200~docker run \\\n  --name web\n\n\techo 1\n\x1b[201~"},
		} {
			t.Run(how.name+", "+mode.name, func(t *testing.T) {
				conn := &keyConn{done: make(chan struct{})}
				defer close(conn.done)
				_, term, tt := mouseTerm(t, a, conn)
				term.Feed([]byte(mode.set))
				tt.Frame()
				tt.SetClipboard(copied)
				how.paste(tt)
				if got := conn.sent(t, term); got != mode.want {
					t.Errorf("sent %q, want %q", got, mode.want)
				}
				// Lines that end with LF are pasted as they were.
				tt.SetClipboard(pasteText(copied))
				how.paste(tt)
				if got := conn.sent(t, term); got != mode.want {
					t.Errorf("LF: sent %q, want %q", got, mode.want)
				}
			})
		}
	}
}

// Only the text changes: a program that reads the clipboard itself is
// still offered the other formats copied with it.
func TestPasteDataKeepsFormats(t *testing.T) {
	d, changed := pasteData(transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.PNG, []byte("a\r\nb")), transfer.Bytes(transfer.Text, []byte("a\r\nb")))))
	text, _ := d.Read(transfer.Text)
	png, _ := d.Read(transfer.PNG)
	if !changed || string(text) != "a\nb" || string(png) != "a\r\nb" {
		t.Errorf("changed %v, text %q, png %q", changed, text, png)
	}
	for _, d := range []transfer.Data{transfer.TextData("a\nb"), transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("a\r\nb"))))} {
		if _, changed := pasteData(d); changed {
			t.Errorf("changed %q", d.Formats())
		}
	}
}
