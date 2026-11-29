package rdpnative

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestScancodes checks that ui.KeyCode's values are the USB HID usage IDs
// the table is keyed by, and a few keys of each kind.
func TestScancodes(t *testing.T) {
	for _, c := range []struct {
		code ui.KeyCode
		want uint16
	}{
		{ui.CodeKeyA, 0x1E},
		{ui.CodeKeyQ, 0x10},
		{ui.CodeKeyZ, 0x2C},
		{ui.CodeDigit1, 0x02},
		{ui.CodeDigit0, 0x0B},
		{ui.CodeEnter, 0x1C},
		{ui.CodeEscape, 0x01},
		{ui.CodeF1, 0x3B},
		{ui.CodeF11, 0x57},
		{ui.CodeF12, 0x58},
		{ui.CodeArrowUp, 0xE048},
		{ui.CodeDelete, 0xE053},
		{ui.CodeNumpadEnter, 0xE01C},
		{ui.CodeNumpad5, 0x4C},
		{ui.CodeIntlBackslash, 0x56},
		{ui.CodeControlLeft, 0x1D},
		{ui.CodeControlRight, 0xE01D},
		{ui.CodeShiftRight, 0x36},
		{ui.CodeAltRight, 0xE038},
		{ui.CodeSuperLeft, 0xE05B},
		{ui.CodeContextMenu, 0xE05D},
	} {
		got, ok := Scancode(uint16(c.code))
		if !ok || got != c.want {
			t.Errorf("Scancode(%#x) = %#x, %v; want %#x", uint16(c.code), got, ok, c.want)
		}
	}
	if _, ok := Scancode(uint16(ui.CodeUnknown)); ok {
		t.Error("CodeUnknown has a scancode")
	}
	// No two keys send the same scancode but the two backslashes, which are
	// one key on any keyboard.
	seen := map[uint16]uint16{}
	for code, sc := range scancodes {
		if other, ok := seen[sc]; ok && !(sc == 0x2B && (code == 0x31 || code == 0x32) && (other == 0x31 || other == 0x32)) {
			t.Errorf("%#x and %#x both send %#x", code, other, sc)
		}
		seen[sc] = code
	}
}
