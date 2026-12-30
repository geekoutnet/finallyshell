package app

import (
	"bytes"
	"runtime"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
)

// pasteGOOS is the system whose clipboard terminals paste; tests set it.
var pasteGOOS = runtime.GOOS

// newTerminal makes a terminal, as terminal.New does, whose pastes send
// each line's end once. Windows ends the lines of copied text with CR LF,
// which the terminal passes on as it is: the shell reads two ends, a blank
// line after every line, which also cuts off a command continued with a
// backslash. Elsewhere copied lines end with LF, and the terminal's own
// paste stays, as OnPaste has it read every format the clipboard holds
// rather than the text alone.
func newTerminal(o terminal.Options) (*terminal.Terminal, error) {
	var term *terminal.Terminal
	if pasteGOOS == "windows" {
		o.OnPaste = func(d transfer.Data) bool {
			d, changed := pasteData(d)
			if changed {
				term.PasteData(d)
			}
			return changed
		}
	}
	term, err := terminal.New(o)
	return term, err
}

// pasteText is text from the clipboard with its lines ended by LF.
func pasteText(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// pasteData is d with its text as pasteText has it, and whether that
// changed it. The other formats stay, for a program that reads the
// clipboard itself, as one that takes images.
func pasteData(d transfer.Data) (transfer.Data, bool) {
	text, err := d.Read(transfer.Text)
	if err != nil || !bytes.Contains(text, []byte("\r\n")) {
		return d, false
	}
	reps := []transfer.Representation{transfer.Bytes(transfer.Text, []byte(pasteText(string(text))))}
	for _, f := range d.Formats() {
		if f == transfer.Text {
			continue
		}
		if b, err := d.Read(f); err == nil {
			reps = append(reps, transfer.Bytes(f, b))
		}
	}
	return transfer.New(transfer.NewItem(reps...)), true
}
