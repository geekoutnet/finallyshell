//go:build !windows

package aicli

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// hideWindow starts the tool in a process group of its own, which close
// kills whole.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// processTree is the process group of the process a session started.
type processTree struct {
	pid int
}

func newProcessTree(p *os.Process) *processTree { return &processTree{pid: p.Pid} }

// kill ends the group: SIGTERM, then SIGKILL for what is left.
func (t *processTree) kill() {
	if syscall.Kill(-t.pid, syscall.SIGTERM) != nil {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(-t.pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	syscall.Kill(-t.pid, syscall.SIGKILL)
}

func (t *processTree) release() {}
