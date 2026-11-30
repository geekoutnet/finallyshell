package monitor

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestComposeRestoreRollback(t *testing.T) {
	for _, tc := range []struct {
		name, fault, calls, oldAt, message string
		newProject, initiallyStopped       bool
		wantSuccess, wantRunning           bool
		wantStage, wantNewFiles            bool
	}{
		{name: "first rename fails", fault: "first-move", calls: "config ps old-down old-up", oldAt: "web", wantRunning: true},
		{name: "down partly succeeds", fault: "old-down", calls: "config ps old-down old-up", oldAt: "web", wantRunning: true},
		{name: "new start fails after swap", fault: "new-up", calls: "config ps old-down new-up new-down old-up", oldAt: "web", wantRunning: true},
		{name: "success", calls: "config ps old-down new-up", oldAt: "web.fs-restore-bak-check", wantSuccess: true, wantNewFiles: true},
		{name: "new project start fails", fault: "new-up", calls: "config new-up new-down", newProject: true, oldAt: "web", wantRunning: true},
		{name: "old project already stopped", fault: "first-move", calls: "config ps old-down", oldAt: "web", initiallyStopped: true},
		{name: "old project already stopped after swap", fault: "new-up", calls: "config ps old-down new-up new-down", oldAt: "web", initiallyStopped: true},
		{name: "staged config fails", fault: "config", calls: "config", oldAt: "web", wantRunning: true},
		{name: "running state query fails", fault: "ps", calls: "config ps", oldAt: "web", wantRunning: true},
		{name: "old directory moved elsewhere", fault: "displaced", calls: "config ps old-down", oldAt: "displaced", wantStage: true, message: "original project directory"},
		{name: "old path now belongs to another directory", fault: "replaced", calls: "config ps old-down", oldAt: "displaced", wantStage: true, message: "original project directory"},
		{name: "old restart fails after down error", fault: "old-down old-up", calls: "config ps old-down old-up", oldAt: "web", wantStage: true, message: "could not restart the original project"},
		{name: "old directory cannot be moved back", fault: "new-up rollback-move", calls: "config ps old-down new-up new-down", oldAt: "web.fs-restore-bak-check", wantStage: true, message: "could not move the original project directory back"},
		{name: "new deployment cannot be stopped", fault: "new-up new-down", calls: "config ps old-down new-up new-down", oldAt: "web.fs-restore-bak-check", wantStage: true, wantNewFiles: true, message: "could not stop the restored project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			oldDir := filepath.Join(root, "web")
			old := Compose{Project: "web", Dir: oldDir, Files: []string{filepath.Join(oldDir, "old.yaml")}}
			target := Compose{Project: "web", Dir: oldDir, Files: []string{"compose.yaml"}}
			if tc.newProject {
				old = Compose{}
				target.Project, target.Dir = "copy", filepath.Join(root, "copy")
			}
			fixture := "services:\n  web:\n    image: example:test\n"
			write := func(name, text string, mode os.FileMode) {
				t.Helper()
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("web/old.yaml", fixture, 0o600)
			if !tc.initiallyStopped {
				write("old-running", "", 0o600)
			}
			write("calls", "", 0o600)
			write("archive/manifest.json", `{"version":1,"project":"web","files":["compose.yaml"]}`, 0o600)
			write("archive/project/compose.yaml", fixture, 0o600)
			write("bin/docker", fakeComposeRestoreDocker, 0o700)
			write("bin/mv", fakeComposeRestoreMove, 0o700)
			archive := filepath.Join(root, "input.tar.gz")
			if out, err := exec.CommandContext(t.Context(), "/bin/tar", "-czf", archive, "-C", filepath.Join(root, "archive"), "manifest.json", "project").CombinedOutput(); err != nil {
				t.Fatalf("tar: %v: %s", err, out)
			}
			cli := ComposeCLI{Flavor: ComposeV2, Engine: DockerCmd{Tool: "docker"}}
			manifest := ComposeBackup{Version: 1, Project: "web", Files: target.Files}
			script, err := cli.RestoreScript(target, old, archive, manifest, "check", true)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-s")
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin", "FIXTURE=" + root, "TARGET=" + target.Project, "FAULT=" + tc.fault}
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantSuccess {
				t.Errorf("exit = %v, want success %t: %s", err, tc.wantSuccess, out)
			}
			if tc.message != "" && !strings.Contains(string(out), "Rollback failed: "+tc.message) {
				t.Errorf("missing rollback error %q: %s", tc.message, out)
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Fields(string(calls)); !slices.Equal(got, strings.Fields(tc.calls)) {
				t.Errorf("calls = %v, want %s; output: %s", got, tc.calls, out)
			}
			checkPath := func(name string, want bool) {
				t.Helper()
				_, err := os.Stat(filepath.Join(root, name))
				if want && err != nil || !want && !os.IsNotExist(err) {
					t.Errorf("%s: stat = %v, want present %t", name, err, want)
				}
			}
			checkPath("old-running", tc.wantRunning)
			for _, dir := range []string{"web", "web.fs-restore-bak-check", "displaced"} {
				checkPath(filepath.Join(dir, "old.yaml"), dir == tc.oldAt)
			}
			checkPath(filepath.Join(target.Project, "compose.yaml"), tc.wantNewFiles)
			checkPath("new-running", tc.wantNewFiles)
			checkPath("input.tar.gz", true)
			stages, err := filepath.Glob(filepath.Join(root, ".fs-compose-restore-*"))
			if err != nil || (len(stages) == 1) != tc.wantStage || len(stages) > 1 {
				t.Errorf("staging directories = %v, %v, want retained %t", stages, err, tc.wantStage)
			}
			if tc.wantStage && len(stages) == 1 && !strings.Contains(string(out), stages[0]) {
				t.Errorf("missing retained staging path in output: %s", out)
			}
			if tc.fault == "replaced" {
				checkPath("web/unrelated.txt", true)
			}
			if tc.fault == "first-move" {
				checkPath("first-move-rejected", true)
			}
		})
	}
}

const fakeComposeRestoreDocker = `#!/bin/sh
[ "$1" = compose ] && [ "$2" = -p ] && [ "$4" = -f ] || exit 98
if [ "$5" = "$FIXTURE/web/old.yaml" ]; then
  [ "$3" = web ] && [ "$(pwd -P)" = "$FIXTURE/web" ] && [ -f "$5" ] || exit 98
  case "$6" in
    ps) [ "$*" = "compose -p web -f $5 ps -q --status running" ] || exit 98; call=ps ;;
    down) call=old-down ;;
    up) call=old-up ;;
    *) exit 98 ;;
  esac
else
  [ "$3" = "$TARGET" ] && [ "$5" = compose.yaml ] && [ -f "$5" ] || exit 98
  case "$6" in
    config) [ "$7" = -q ] || exit 98; call=config ;;
    up|down) [ "$(pwd -P)" = "$FIXTURE/$TARGET" ] || exit 98; call=new-$6 ;;
    *) exit 98 ;;
  esac
fi
printf '%s\n' "$call" >> "$FIXTURE/calls"
case "$call" in
  old-down) rm -f -- "$FIXTURE/old-running" ;;
  ps) if [ -f "$FIXTURE/old-running" ]; then printf '%s\n' deadbeef; fi ;;
  new-up) touch -- "$FIXTURE/new-running" ;;
esac
case " $FAULT " in *" $call "*) exit 42 ;; esac
case "$call" in
  old-up) touch -- "$FIXTURE/old-running" ;;
  new-down) rm -f -- "$FIXTURE/new-running" ;;
esac
`

const fakeComposeRestoreMove = `#!/bin/sh
src= dest=
for arg do src=$dest; dest=$arg; done
case "$src:$dest" in
  "$FIXTURE/web:$FIXTURE/web.fs-restore-bak-check")
    case "$FAULT" in
      first-move) [ ! -e "$FIXTURE/old-running" ] || exit 98; touch -- "$FIXTURE/first-move-rejected"; exit 42 ;;
      displaced|replaced)
        /bin/mv -T -- "$src" "$FIXTURE/displaced" || exit 98
        if [ "$FAULT" = replaced ]; then
          mkdir -- "$src" && touch -- "$src/unrelated.txt" || exit 98
        fi
        exit 42 ;;
    esac ;;
  "$FIXTURE/web.fs-restore-bak-check:$FIXTURE/web")
    case " $FAULT " in *' rollback-move '*) exit 42 ;; esac ;;
esac
exec /bin/mv "$@"
`
