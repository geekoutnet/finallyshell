// Package rdpnative binds libfinallyrdp, the C API over IronRDP in
// native/rdpcore, which it loads at run time with purego, as MyGo's
// terminal loads libghostty-vt: the app needs no cgo.
package rdpnative

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	fnVersion     func() *byte
	fnConnect     func(options string, err *byte, errlen uintptr) uintptr
	fnCertSHA256  func(s uintptr, out *byte)
	fnLogin       func(s uintptr) int32
	fnPoll        func(s uintptr, timeoutMS uint32) int32
	fnSize        func(s uintptr, w, h *uint32)
	fnCopy        func(s uintptr, dst *byte, dw, dh uint32, stride uintptr, out *uint32) int32
	fnKey         func(s uintptr, scancode uint16, down int32)
	fnUnicode     func(s uintptr, ch uint32, down int32)
	fnMouseMove   func(s uintptr, x, y uint16)
	fnMouseButton func(s uintptr, button uint32, down int32)
	fnWheel       func(s uintptr, vertical int32, units int16)
	fnReleaseAll  func(s uintptr)
	fnSyncLocks   func(s uintptr, scroll, num, caps int32)
	fnResize      func(s uintptr, w, h uint32)
	fnClipSet     func(s uintptr, text *byte)
	fnClipGet     func(s uintptr, buf *byte, n uintptr) int
	fnGraphics    func(s uintptr) int32
	fnError       func(s uintptr, buf *byte, n uintptr)
	fnClose       func(s uintptr)
)

var symbols = []struct {
	name string
	fn   any
}{
	{"frdp_version", &fnVersion},
	{"frdp_connect", &fnConnect},
	{"frdp_cert_sha256", &fnCertSHA256},
	{"frdp_login", &fnLogin},
	{"frdp_poll", &fnPoll},
	{"frdp_size", &fnSize},
	{"frdp_copy", &fnCopy},
	{"frdp_key", &fnKey},
	{"frdp_unicode", &fnUnicode},
	{"frdp_mouse_move", &fnMouseMove},
	{"frdp_mouse_button", &fnMouseButton},
	{"frdp_wheel", &fnWheel},
	{"frdp_release_all", &fnReleaseAll},
	{"frdp_sync_locks", &fnSyncLocks},
	{"frdp_resize", &fnResize},
	{"frdp_clipboard_set", &fnClipSet},
	{"frdp_clipboard_get", &fnClipGet},
	{"frdp_graphics", &fnGraphics},
	{"frdp_error", &fnError},
	{"frdp_close", &fnClose},
}

var lib struct {
	mu     sync.Mutex
	loaded bool
	err    error
}

// Load loads the library at path. Only the first call loads one: later
// calls report how it went, whatever their path.
func Load(path string) error {
	lib.mu.Lock()
	defer lib.mu.Unlock()
	if lib.loaded || lib.err != nil {
		return lib.err
	}
	lib.err = load(path)
	lib.loaded = lib.err == nil
	return lib.err
}

func load(path string) error {
	if !Supported {
		return fmt.Errorf("rdpnative: not supported on this platform")
	}
	h, err := open(path)
	if err != nil {
		return fmt.Errorf("loading %s: %w", path, err)
	}
	for _, s := range symbols {
		addr, err := sym(h, s.name)
		if err != nil {
			return fmt.Errorf("%s is not a libfinallyrdp this package binds: %w", path, err)
		}
		purego.RegisterFunc(s.fn, addr)
	}
	return nil
}

// Version is the loaded library's version.
func Version() string { return goString(fnVersion()) }

// goString copies the NUL-terminated string at p.
func goString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

// cString is the text in buf up to its first NUL.
func cString(buf []byte) string {
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}
