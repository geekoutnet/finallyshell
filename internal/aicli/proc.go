package aicli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// proc is a tool's running process: its stdin, its stdout as lines, the end
// of its stderr, and its whole process tree, which close kills.
type proc struct {
	name  string // as errors name it, "Claude Code"
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan []byte // stdout, line by line, closed at its end; read to it
	tree  *processTree

	wmu sync.Mutex // writes to stdin

	stderr tailBuffer

	done    chan struct{} // closed when the process has exited
	waitErr error         // why it exited, set before done closes

	closeOnce sync.Once
}

// maxLine bounds a line of a tool's output: a reply's whole text or a
// model list comes in one.
const maxLine = 64 << 20

// startProc starts path with args in dir, its extra environment added to
// this process's.
func startProc(name, path string, args []string, dir string, env []string) (*proc, error) {
	prog, pargs := resolveProgram(path)
	cmd := exec.Command(prog, append(pargs, args...)...)
	cmd.Dir = dir
	cmd.Env = childEnv(prog, env)
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Its own pipe rather than StdoutPipe, which Wait closes at the exit,
	// though the last lines may not have been read yet.
	stdout, w, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	cmd.Stdout = w
	p := &proc{name: name, cmd: cmd, stdin: stdin, lines: make(chan []byte, 64), done: make(chan struct{})}
	cmd.Stderr = &p.stderr
	err = cmd.Start()
	w.Close()
	if err != nil {
		stdout.Close()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	p.tree = newProcessTree(cmd.Process)
	go p.read(stdout)
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// read splits stdout into lines, to its end: when the process, and all
// that it started with its stdout, have exited.
func (p *proc) read(stdout *os.File) {
	defer close(p.lines)
	defer stdout.Close()
	r := bufio.NewReaderSize(stdout, 64<<10)
	var long []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if len(long)+len(chunk) <= maxLine {
				long = append(long, chunk...)
			}
			continue
		}
		line := append(long, chunk...)
		long = nil
		if line = bytes.TrimSpace(line); len(line) > 0 {
			p.lines <- bytes.Clone(line)
		}
		if err != nil {
			return
		}
	}
}

// write sends one line to the tool's stdin.
func (p *proc) write(line []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	select {
	case <-p.done:
		return p.exitError()
	default:
	}
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write to %s: %w", p.name, err)
	}
	return nil
}

// exitError says that the process has exited, and why, as it said.
func (p *proc) exitError() error {
	msg := strings.TrimSpace(p.stderr.String())
	if i := strings.LastIndexByte(msg, '\n'); len(msg) > 600 && i >= 0 {
		msg = msg[i+1:]
	}
	if msg != "" {
		return fmt.Errorf("%s exited: %v: %s", p.name, p.waitErr, msg)
	}
	return fmt.Errorf("%s exited: %v", p.name, p.waitErr)
}

// close stops the process and all it started, and waits for it.
func (p *proc) close() {
	p.closeOnce.Do(func() {
		p.wmu.Lock()
		p.stdin.Close()
		p.wmu.Unlock()
		// A tool that ends at the end of its input gets a moment to.
		select {
		case <-p.done:
		case <-time.After(300 * time.Millisecond):
		}
		p.tree.kill()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
		}
		p.tree.release()
	})
}

// childEnv is this process's environment with extra set, and the program's
// folder first on PATH: an npm tool's #!/usr/bin/env node finds the node
// it was installed with, which a GUI app's PATH may lack.
func childEnv(prog string, extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			ek, _, _ := strings.Cut(e, "=")
			if envKeyEqual(ek, k) {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	if dir := filepath.Dir(prog); filepath.IsAbs(prog) {
		pathKey := "PATH"
		cur := ""
		for _, e := range env {
			k, v, _ := strings.Cut(e, "=")
			if envKeyEqual(k, "PATH") {
				pathKey, cur = k, v
			}
		}
		set(pathKey + "=" + dir + string(os.PathListSeparator) + cur)
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

func envKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// resolveProgram is the program to run for path and the arguments before
// the tool's own. An npm .cmd shim on Windows is read for the program it
// runs, its .exe or node with its script, so that no argument goes through
// cmd.exe, which mangles quotes, % and newlines.
func resolveProgram(path string) (string, []string) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".cmd" && ext != ".bat" {
		return path, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return path, nil
	}
	target := shimTarget(string(data), filepath.Dir(path))
	if target == "" {
		return path, nil
	}
	switch strings.ToLower(filepath.Ext(target)) {
	case ".exe":
		return target, nil
	case ".js", ".cjs", ".mjs":
		node := filepath.Join(filepath.Dir(path), "node.exe")
		if _, err := os.Stat(node); err != nil {
			if node, err = exec.LookPath("node"); err != nil {
				return path, nil
			}
		}
		return node, []string{target}
	}
	return path, nil
}

// shimTarget is the program or script an npm, pnpm or yarn .cmd shim
// runs: the last quoted path under the shim's folder that exists.
func shimTarget(script, dir string) string {
	target := ""
	for rest := script; ; {
		i := strings.Index(rest, `"%`)
		if i < 0 {
			break
		}
		rest = rest[i+1:]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			break
		}
		quoted := rest[:j]
		rest = rest[j+1:]
		var rel string
		for _, prefix := range []string{"%dp0%", "%~dp0"} {
			if r, ok := strings.CutPrefix(quoted, prefix); ok {
				rel = r
			}
		}
		if rel == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(rel))
		if ext != ".exe" && ext != ".js" && ext != ".cjs" && ext != ".mjs" {
			continue
		}
		p := filepath.Join(dir, strings.TrimLeft(rel, `\/`))
		if strings.EqualFold(filepath.Base(p), "node.exe") {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			target = p
		}
	}
	return target
}

// tailBuffer keeps the last few KiB written to it: a tool's stderr, for
// the error when it exits.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 4 << 10

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > tailSize {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-tailSize:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// queue is an unbounded queue: what a tool's reader hands the turn, so
// the reader never waits for it.
type queue[T any] struct {
	mu    sync.Mutex
	items []T
	ready chan struct{}
}

func newQueue[T any]() *queue[T] { return &queue[T]{ready: make(chan struct{}, 1)} }

func (q *queue[T]) push(v T) {
	q.mu.Lock()
	q.items = append(q.items, v)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// pop waits for the next item, until ctx is done or stop closes.
func (q *queue[T]) pop(ctx context.Context, stop <-chan struct{}) (T, error) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			v := q.items[0]
			var zero T
			q.items[0] = zero
			q.items = q.items[1:]
			q.mu.Unlock()
			return v, nil
		}
		q.mu.Unlock()
		var zero T
		select {
		case <-q.ready:
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-stop:
			// What came before the end is still delivered.
			q.mu.Lock()
			n := len(q.items)
			q.mu.Unlock()
			if n == 0 {
				return zero, errStopped
			}
		}
	}
}

var errStopped = errors.New("stopped")
