package monitor

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These are two ordinary testbox Nginx instances, not a BaoTa install.
// A manual read proves nothing about automatic binding to either process.
func TestNginxInstanceReadOnlyManualConfigLive(t *testing.T) {
	box := newNginxInstanceFixtureBox(t)
	instances := startNginxInstanceFixture(t, box)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	_, _, err := box.read(ctx, SystemCommand("test", "!", instances[0].Executable, "-ef", instances[1].Executable))
	if err != nil {
		t.Fatal("the fixtures did not use separate executable files")
	}
	for _, f := range instances {
		url := fmt.Sprintf("http://127.0.0.1:%d/", f.Port)
		out, _, err := box.read(ctx, SystemCommand("/usr/bin/curl", "-q", "--noproxy", "*", "-fsS", "--max-time", "3", url))
		if err != nil || out != f.Marker {
			t.Fatal("the fixture did not serve its own loopback listener")
		}
	}

	// Track the two known master/worker groups and their configuration files
	// without depending on the Nginx discovery probe. Exclude access times:
	// the kernel may update those on any ordinary read.
	observe := func() string {
		t.Helper()
		args := []string{"/usr/bin/python3", "-I", "-S", "-c", `import os, sys
from pathlib import Path
args = sys.argv[1:]
for i in range(0, len(args), 5):
    pid, ticks, exe, main, site = args[i:i+5]
    proc = Path('/proc') / pid
    stat = (proc / 'stat').read_text().rsplit(') ', 1)[1].split()
    if stat[0] == 'Z' or stat[19] != ticks or os.readlink(proc / 'exe') != exe:
        sys.exit(1)
    workers = sorted((proc / 'task' / pid / 'children').read_text().split())
    if not workers:
        sys.exit(1)
    print(pid, ticks, workers)
    for file in (Path(main).parent, exe, main, site):
        s = os.stat(file, follow_symlinks=False)
        print(s.st_dev, s.st_ino, s.st_mode, s.st_size, s.st_mtime_ns, s.st_ctime_ns)`}
		for _, f := range instances {
			args = append(args, strconv.Itoa(f.Process.PID), strconv.FormatUint(f.Process.StartTicks, 10), f.Executable, f.Config, f.Site)
		}
		out, _, err := box.read(ctx, SystemCommand(args...))
		if err != nil || out == "" {
			t.Fatal("could not verify the known fixture processes and files")
		}
		return out
	}
	before := observe()
	for i, f := range instances {
		t.Run(f.Marker, func(t *testing.T) {
			other := instances[1-i]
			out, _, err := box.read(ctx, other.withPath("command -v nginx"))
			if err != nil || strings.TrimSpace(out) != other.Executable || other.Executable == f.Executable {
				t.Fatal("PATH did not resolve to the other fixture's executable")
			}

			main, site := f.configText()
			for _, tc := range []struct{ name, file, want string }{
				{"main_with_unexpanded_include", f.Config, main},
				{"explicit_site_not_main", f.Site, site},
				{"missing_file_does_not_fall_back", f.Prefix + "missing.conf", ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					calls := 0
					got, err := ReadNginxManualConfig(ctx, func(ctx context.Context, script string) (string, string, error) {
						calls++
						// Do not dispatch anything but the isolated file reader on
						// SSH, even if the product regresses to a probe or action.
						allowed := "if [ ! -x '/usr/bin/python3' ]; then\n" +
							SystemCommand("printf", "%s", nginxManualUnavailable) + "\nexit 0\nfi\n" +
							"exec " + SystemCommand("/usr/bin/python3", "-I", "-S", "-c", nginxManualReader, strconv.Itoa(SystemEditLimit), tc.file) + "\n"
						if calls != 1 || script != allowed {
							t.Fatal("unexpected remote command in a manual preview")
						}
						return box.read(ctx, other.withPath(script))
					}, tc.file)
					if calls != 1 {
						t.Fatal("manual preview did not issue exactly one SSH read")
					}
					if tc.want == "" {
						if got != "" || !errors.Is(err, errNginxManualRead) {
							t.Fatal("missing explicit file did not fail closed")
						}
					} else if err != nil || got != tc.want {
						t.Fatal("manual preview did not return exactly the selected file")
					}
				})
			}
		})
	}
	if after := observe(); after != before {
		t.Fatal("manual previews changed fixture files or master/worker groups")
	}
}
