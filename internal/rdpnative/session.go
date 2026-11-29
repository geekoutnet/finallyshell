package rdpnative

import (
	"encoding/json"
	"errors"
	"image"
	"sync"
	"time"
)

// Options are what Connect connects to and logs in with.
type Options struct {
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Domain   string `json:"domain,omitempty"`
	// Width and Height are the desktop's size the client asks for.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// ClientName is the name the server shows for this computer.
	ClientName string `json:"client_name,omitempty"`
	// Clipboard shares text on the clipboard.
	Clipboard bool `json:"clipboard,omitempty"`
	// NoNLA logs in without CredSSP (NLA), with TLS alone: the server
	// then shows its own login screen when the password does not do.
	NoNLA bool `json:"-"`
	// NoGraphics turns off the graphics pipeline, for the core protocol's
	// bitmaps; OpenH264 is Cisco's library (FetchOpenH264), for H.264 where
	// Windows' own decoder is not.
	NoGraphics bool   `json:"-"`
	OpenH264   string `json:"openh264,omitempty"`
	// Program starts instead of the desktop, in ProgramFolder.
	Program       string `json:"program,omitempty"`
	ProgramFolder string `json:"program_folder,omitempty"`
	// Timeout bounds each wait for the server while connecting.
	Timeout time.Duration `json:"-"`
}

// Events are what a Poll saw.
type Events int32

const (
	// Updated: the desktop's picture changed; Copy copies the change.
	Updated Events = 1
	// Ended: the server ended the session, as when the user signed out.
	Ended Events = 2
	// Resized: the server changed the desktop's size; Size is the new one,
	// and Copy wants an image of it.
	Resized Events = 4
	// Clipboard: the server's clipboard has new text; see RemoteClipboard.
	Clipboard Events = 8
)

// ErrClosed is the error of a session used after Close.
var ErrClosed = errors.New("rdpnative: session closed")

// A Session is one connection. Poll it from one goroutine; send input
// from any; Close it once polling has stopped.
type Session struct {
	mu sync.Mutex
	h  uintptr
}

// Connect connects to o's server and runs the TLS handshake, but sends no
// credentials yet: check CertSHA256, then Login.
func Connect(o Options) (*Session, error) {
	if !lib.loaded {
		return nil, errors.New("rdpnative: library not loaded")
	}
	opts := struct {
		Options
		Timeout  int  `json:"timeout,omitempty"`
		NLA      bool `json:"nla"`
		Graphics bool `json:"graphics"`
	}{o, int(o.Timeout / time.Second), !o.NoNLA, !o.NoGraphics}
	b, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	errbuf := make([]byte, 512)
	h := fnConnect(string(b), &errbuf[0], uintptr(len(errbuf)))
	if h == 0 {
		return nil, errors.New(cString(errbuf))
	}
	return &Session{h: h}, nil
}

func (s *Session) handle() uintptr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.h
}

// CertSHA256 is the SHA-256 of the server's TLS certificate.
func (s *Session) CertSHA256() (sum [32]byte) {
	if h := s.handle(); h != 0 {
		fnCertSHA256(h, &sum[0])
	}
	return sum
}

func (s *Session) lastError() error {
	buf := make([]byte, 1024)
	fnError(s.handle(), &buf[0], uintptr(len(buf)))
	return errors.New(cString(buf))
}

// Login logs in (NLA where the server asks for it) and finishes the
// connection sequence.
func (s *Session) Login() error {
	h := s.handle()
	if h == 0 {
		return ErrClosed
	}
	if fnLogin(h) != 0 {
		return s.lastError()
	}
	return nil
}

// Poll handles what the server sends for up to timeout and sends the input
// queued since the last Poll.
func (s *Session) Poll(timeout time.Duration) (Events, error) {
	h := s.handle()
	if h == 0 {
		return 0, ErrClosed
	}
	r := fnPoll(h, uint32(max(timeout/time.Millisecond, 1)))
	if r < 0 {
		return 0, s.lastError()
	}
	return Events(r), nil
}

// Graphics is what the picture comes as.
type Graphics int32

// The Graphics values.
const (
	// Bitmaps: the core protocol's bitmap updates.
	Bitmaps Graphics = iota
	// GraphicsPipeline: ClearCodec, RemoteFX Progressive and the like.
	GraphicsPipeline
	// H264: the graphics pipeline with H.264 (AVC420).
	H264
	// H264FullColor: with H.264 in full color (AVC444).
	H264FullColor
)

// Graphics reports the highest graphics mode that actually produced pixels
// in this session so far, not just what the server agreed to send.
func (s *Session) Graphics() Graphics {
	if h := s.handle(); h != 0 {
		return Graphics(fnGraphics(h))
	}
	return Bitmaps
}

// EndReason says why the session ended, after a Poll reported Ended.
func (s *Session) EndReason() string {
	if s.handle() == 0 {
		return ""
	}
	return s.lastError().Error()
}

// Size is the desktop's size in pixels, after Login.
func (s *Session) Size() (w, h int) {
	var sw, sh uint32
	if hd := s.handle(); hd != 0 {
		fnSize(hd, &sw, &sh)
	}
	return int(sw), int(sh)
}

// ErrSize is Copy's error for an image that is not of the desktop's size,
// as after the server resized it: Copy again into one of Size.
var ErrSize = errors.New("rdpnative: the image is not of the desktop's size")

// Copy copies the pixels that changed since the last Copy into img, which
// is of the desktop's size and starts at (0, 0), and returns the rectangle
// it copied, empty when nothing changed. Call it from the goroutine that
// polls.
func (s *Session) Copy(img *image.RGBA) (image.Rectangle, error) {
	h := s.handle()
	if h == 0 {
		return image.Rectangle{}, ErrClosed
	}
	if len(img.Pix) == 0 || img.Rect.Min != (image.Point{}) {
		return image.Rectangle{}, ErrSize
	}
	var r [4]uint32
	switch fnCopy(h, &img.Pix[0], uint32(img.Rect.Dx()), uint32(img.Rect.Dy()), uintptr(img.Stride), &r[0]) {
	case 0:
		return image.Rectangle{}, nil
	case -1:
		return image.Rectangle{}, ErrSize
	}
	return image.Rect(int(r[0]), int(r[1]), int(r[0]+r[2]), int(r[1]+r[3])), nil
}

// Resize asks the server to change the desktop to w×h, which servers with
// display control do (Windows 8.1, Server 2012 R2 and later): a later Poll
// reports Resized. Others keep their size, and the app scales the picture.
func (s *Session) Resize(w, h int) {
	if hd := s.handle(); hd != 0 {
		fnResize(hd, uint32(max(w, 0)), uint32(max(h, 0)))
	}
}

// ReleaseAll releases every key and button held, as when the window loses
// focus with keys down.
func (s *Session) ReleaseAll() {
	if h := s.handle(); h != 0 {
		fnReleaseAll(h)
	}
}

// SyncLocks sets the lock keys on the server as they are here, as when the
// window gets focus.
func (s *Session) SyncLocks(scroll, num, caps bool) {
	if h := s.handle(); h != 0 {
		fnSyncLocks(h, b2i(scroll), b2i(num), b2i(caps))
	}
}

// SetClipboard offers text as what this computer's clipboard holds, for
// pasting on the server.
func (s *Session) SetClipboard(text string) {
	if h := s.handle(); h != 0 {
		b := append([]byte(text), 0)
		fnClipSet(h, &b[0])
	}
}

// RemoteClipboard is the text last copied on the server, and whether there
// is any.
func (s *Session) RemoteClipboard() (string, bool) {
	h := s.handle()
	if h == 0 {
		return "", false
	}
	buf := make([]byte, 4096)
	for {
		n := fnClipGet(h, &buf[0], uintptr(len(buf)))
		if n < 0 {
			return "", false
		}
		if n < len(buf) {
			return string(buf[:n]), true
		}
		buf = make([]byte, n+1)
	}
}

// Key sends a key by its PC/AT set 1 scancode, 0xE0xx for extended keys.
func (s *Session) Key(scancode uint16, down bool) {
	if h := s.handle(); h != 0 {
		fnKey(h, scancode, b2i(down))
	}
}

// Unicode sends a typed character, for keys that have no scancode.
func (s *Session) Unicode(r rune, down bool) {
	if h := s.handle(); h != 0 {
		fnUnicode(h, uint32(r), b2i(down))
	}
}

// MouseMove moves the pointer to (x, y), in desktop pixels.
func (s *Session) MouseMove(x, y int) {
	if h := s.handle(); h != 0 {
		fnMouseMove(h, clampU16(x), clampU16(y))
	}
}

// Mouse buttons for MouseButton.
const (
	ButtonLeft = iota
	ButtonMiddle
	ButtonRight
	ButtonBack
	ButtonForward
)

// MouseButton presses or releases a button.
func (s *Session) MouseButton(button int, down bool) {
	if h := s.handle(); h != 0 {
		fnMouseButton(h, uint32(button), b2i(down))
	}
}

// Wheel turns the wheel by units of 1/120 of a notch, positive away from
// the user; vertical false is the horizontal wheel.
func (s *Session) Wheel(vertical bool, units int) {
	if h := s.handle(); h != 0 {
		fnWheel(h, b2i(vertical), int16(max(min(units, 32767), -32768)))
	}
}

// Close ends the session and frees it. Stop polling first.
func (s *Session) Close() {
	s.mu.Lock()
	h := s.h
	s.h = 0
	s.mu.Unlock()
	if h != 0 {
		fnClose(h)
	}
}

func b2i(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func clampU16(v int) uint16 { return uint16(max(min(v, 65535), 0)) }
