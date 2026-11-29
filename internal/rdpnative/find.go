package rdpnative

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
)

// LibraryName is the library's file on this platform.
func LibraryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "libfinallyrdp.dylib"
	case "windows":
		return "finallyrdp.dll"
	}
	return "libfinallyrdp.so"
}

// ErrNoLibrary is LibraryPath's error when the app has no library, as a
// build of the app made without native/rdpcore's.
var ErrNoLibrary = errors.New("rdpnative: libfinallyrdp is not in the app")

// LibraryPath returns the library the app loads, the first of:
//
//   - the file $FINALLYSHELL_RDP_LIB names;
//   - the one among the app's resources, where native/rdpcore/build.sh
//     puts it for `mygo build` to ship, signed with the app, at the top of
//     the resources of a packaged app and in resources/<goos>-<goarch>/
//     under `go run`;
//   - the one next to the executable.
func LibraryPath() (string, error) {
	if p := os.Getenv("FINALLYSHELL_RDP_LIB"); p != "" {
		return p, nil
	}
	name := LibraryName()
	var dirs []string
	if dir, err := mygo.App.Path(mygo.PathResources); err == nil {
		dirs = append(dirs, dir, filepath.Join(dir, runtime.GOOS+"-"+runtime.GOARCH))
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", ErrNoLibrary
}

// Available loads the library, once, from LibraryPath, and tells whether
// it is there to use.
func Available() error {
	lib.mu.Lock()
	done := lib.loaded || lib.err != nil
	lib.mu.Unlock()
	if done {
		return Load("")
	}
	p, err := LibraryPath()
	if err != nil {
		lib.mu.Lock()
		defer lib.mu.Unlock()
		if !lib.loaded && lib.err == nil {
			lib.err = err
		}
		return lib.err
	}
	return Load(p)
}
