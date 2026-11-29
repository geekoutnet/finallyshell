package aicli

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// versionTimeout bounds a tool's --version: an npm tool starts node.
const versionTimeout = 5 * time.Second

func detect(ctx context.Context, agents []Agent) []Found {
	found := make([]Found, len(agents))
	var wg sync.WaitGroup
	for i, agent := range agents {
		found[i].Agent = agent
		path := findProgram(agent.Command)
		if path == "" {
			continue
		}
		found[i].Path = path
		wg.Add(1)
		go func(f *Found) {
			defer wg.Done()
			f.Version, f.Err = programVersion(ctx, f.Path)
		}(&found[i])
	}
	wg.Wait()
	return found
}

// programVersion is the first line of the program's --version.
func programVersion(ctx context.Context, path string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, versionTimeout)
	defer stop()
	prog, args := resolveProgram(path)
	cmd := exec.Command(prog, append(args, "--version")...)
	cmd.Env = childEnv(prog, nil)
	cmd.Dir = os.TempDir()
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second // for a child that keeps the output open
	if err := cmd.Start(); err != nil {
		return "", err
	}
	// The process tree goes on a timeout, as a session's does on Close.
	tree := newProcessTree(cmd.Process)
	defer tree.release()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var err error
	select {
	case err = <-waited:
	case <-ctx.Done():
		tree.kill()
		<-waited
		return "", ctx.Err()
	}
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			return line, nil
		}
	}
	return "", err
}

// findProgram is the program's absolute path: as given if it is a path,
// else on PATH or where the tools' installers put them, which a GUI app's
// PATH may lack; "" when there is none.
func findProgram(command string) string {
	if command == "" {
		return ""
	}
	if strings.ContainsAny(command, `/\`) {
		if p := executable(command); p != "" {
			return p
		}
		return ""
	}
	if p, err := exec.LookPath(command); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	for _, dir := range installDirs() {
		if p := executable(filepath.Join(dir, command)); p != "" {
			return p
		}
	}
	return ""
}

// executable is path, or path with one of Windows' program extensions,
// if that is a file.
func executable(path string) string {
	candidates := []string{path}
	if runtime.GOOS == "windows" && filepath.Ext(path) == "" {
		candidates = []string{path + ".exe", path + ".cmd", path + ".bat"}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
				continue
			}
			return c
		}
	}
	return ""
}

// installDirs are where the tools' installers and Node's package managers
// put programs.
func installDirs() []string {
	home, _ := os.UserHomeDir()
	var dirs []string
	add := func(parts ...string) {
		if parts[0] == "" {
			return
		}
		dirs = append(dirs, filepath.Join(parts...))
	}
	if runtime.GOOS == "windows" {
		appData, local := os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")
		add(appData, "npm")
		add(local, "agy", "bin")
		add(local, "pnpm")
		add(local, "Volta", "bin")
		add(local, "Programs", "OpenAI", "Codex", "bin")
		add(local, "qwen-code", "bin")
		add(os.Getenv("NVM_SYMLINK"))
		add(os.Getenv("ProgramFiles"), "nodejs")
	}
	add(home, ".local", "bin")
	add(home, ".claude", "local")
	add(home, ".opencode", "bin")
	add(home, ".bun", "bin")
	add(home, ".volta", "bin")
	add(home, ".npm-global", "bin")
	add(home, ".agy", "bin")
	if runtime.GOOS != "windows" {
		add(home, ".antigravity", "bin")
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
		// nvm's Node versions, newest last as their names sort.
		if matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); len(matches) > 0 {
			for i := len(matches) - 1; i >= 0; i-- {
				dirs = append(dirs, matches[i])
			}
		}
	}
	if prefix := os.Getenv("NPM_CONFIG_PREFIX"); prefix != "" {
		if runtime.GOOS == "windows" {
			add(prefix)
		} else {
			add(prefix, "bin")
		}
	}
	return dirs
}
