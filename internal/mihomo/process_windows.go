package mihomo

import (
	"errors"
	"os"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PROC_THREAD_ATTRIBUTE_JOB_LIST assigns the process when it is created,
// so a crash between CreateProcess and readiness cannot leave it behind.
const jobListAttribute = 0x0002000d

func startKernelChild(exe, dir string, output *os.File, args []string) (kernelChild, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return kernelChild{}, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return kernelChild{}, err
	}
	process, err := createKernelProcess(exe, dir, output, args, job)
	if err != nil {
		_ = windows.CloseHandle(job)
		return kernelChild{}, err
	}
	closeJob := sync.OnceFunc(func() { _ = windows.CloseHandle(job) })
	return kernelChild{
		kill: closeJob,
		wait: func() int {
			defer windows.CloseHandle(process)
			defer closeJob()
			if _, err := windows.WaitForSingleObject(process, windows.INFINITE); err != nil {
				return -1
			}
			var code uint32
			if err := windows.GetExitCodeProcess(process, &code); err != nil {
				return -1
			}
			return int(code)
		},
	}, nil
}

func createKernelProcess(exe, dir string, output *os.File, args []string, job windows.Handle) (windows.Handle, error) {
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return 0, err
	}
	var cwd *uint16
	if dir != "" {
		cwd, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			return 0, err
		}
	}
	input, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer input.Close()
	handles := [2]windows.Handle{}
	for i, file := range []*os.File{input, output} {
		current := windows.CurrentProcess()
		if err := windows.DuplicateHandle(current, windows.Handle(file.Fd()), current, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return 0, err
		}
		defer windows.CloseHandle(handles[i])
	}
	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attributes.Delete()
	if err := attributes.Update(jobListAttribute, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return 0, err
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles), unsafe.Sizeof(handles)); err != nil {
		return 0, err
	}
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[1]
	startup.ProcThreadAttributeList = attributes.List()
	var info windows.ProcessInformation
	env := utf16.Encode([]rune(strings.Join(kernelEnvironment(), "\x00") + "\x00\x00"))
	flags := uint32(windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, &env[0], cwd, &startup.StartupInfo, &info); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(info.Thread)
	return info.Process, nil
}

func retryKernelFileError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
