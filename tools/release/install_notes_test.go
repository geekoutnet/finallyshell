package main

import (
	"os"
	"strings"
	"testing"
)

// The install notes go into every release's body: a closing code fence
// with text after it never closes, and GitHub shows the rest of the notes
// as code.
func TestReleaseInstallNotesCloseTheirCodeBlocks(t *testing.T) {
	data, err := os.ReadFile("../../.github/release-install.md")
	if err != nil {
		t.Fatal(err)
	}
	open := false
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "```") {
			continue
		}
		if open {
			if trimmed != "```" {
				t.Errorf("line %d: a closing fence must be alone on its line: %q", i+1, line)
			}
			open = false
			continue
		}
		if info := strings.TrimPrefix(trimmed, "```"); strings.ContainsAny(info, " \t") {
			t.Errorf("line %d: an opening fence takes only a language: %q", i+1, line)
		}
		open = true
	}
	if open {
		t.Error("a code block is never closed")
	}
}
