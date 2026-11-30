//go:build !windows

package mihomo

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// The watchdog shares the kernel's process group. Only the app holds the
// write end of fd 3, so a crash closes it and the watchdog kills the group.
// The executable and its arguments are passed as separate shell arguments.
const kernelWatchdog = `
( IFS= read -r unused <&3 || kill -KILL 0 ) </dev/null >/dev/null 2>&1 &
exec 3<&-
exec "$@"
`

func startKernelChild(exe, dir string, output *os.File, args []string) (kernelChild, error) {
	lifetime, owner, err := os.Pipe()
	if err != nil {
		return kernelChild{}, err
	}
	defer lifetime.Close()
	cmd := exec.Command("/bin/sh", append([]string{"-c", kernelWatchdog, "mihomo-watchdog", exe}, args...)...)
	cmd.Dir = dir
	cmd.Env = kernelEnvironment()
	cmd.Stdout, cmd.Stderr = output, output
	cmd.ExtraFiles = []*os.File{lifetime}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = owner.Close()
		return kernelChild{}, err
	}
	stop := sync.OnceFunc(func() { _ = owner.Close() })
	return kernelChild{
		kill: stop,
		wait: func() int {
			_ = cmd.Wait()
			stop()
			return cmd.ProcessState.ExitCode()
		},
	}, nil
}

func retryKernelFileError(error) bool { return false }
