package sshx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

var testAgentPipeID atomic.Uint64

func TestDialWithPeerCanceledDuringAgentListNamedPipe(t *testing.T) {
	path := fmt.Sprintf(`\\.\pipe\finallyshell-test-agent-list-%d-%d`, os.Getpid(), testAgentPipeID.Add(1))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != windows.InvalidHandle {
			windows.CloseHandle(h)
		}
	}()
	checkAgentListCancellation(t, path, func() (io.ReadCloser, error) {
		event, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			return nil, err
		}
		defer windows.CloseHandle(event)
		overlap := windows.Overlapped{HEvent: event}
		err = windows.ConnectNamedPipe(h, &overlap)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			status, waitErr := windows.WaitForSingleObject(event, 5000)
			if waitErr != nil || status != windows.WAIT_OBJECT_0 {
				windows.CancelIoEx(h, &overlap)
				var n uint32
				windows.GetOverlappedResult(h, &overlap, &n, true)
				return nil, fmt.Errorf("wait for agent pipe: status %d, error %v", status, waitErr)
			}
			var n uint32
			err = windows.GetOverlappedResult(h, &overlap, &n, false)
		}
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			return nil, err
		}
		// Connect with a private event before attaching the Go I/O poller.
		pipe := os.NewFile(uintptr(h), path)
		h = windows.InvalidHandle
		if err := pipe.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			pipe.Close()
			return nil, err
		}
		return pipe, nil
	})
}
