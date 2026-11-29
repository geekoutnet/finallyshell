package rdpnative

import (
	"context"
	"encoding/hex"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLive connects to the RDP server that $FINALLYSHELL_TEST_RDP names,
// as "host:port user", with the password $FINALLYSHELL_TEST_RDP_PASSWORD
// and the library at $FINALLYSHELL_RDP_LIB, and saves what it shows to
// $SHOT_DIR/rdp.png. With $FINALLYSHELL_TEST_RDP_TYPE=1 it also clicks and
// types, which only a disposable server should get: the test server's
// xterm runs what it types.
func TestLive(t *testing.T) {
	spec, path := os.Getenv("FINALLYSHELL_TEST_RDP"), os.Getenv("FINALLYSHELL_RDP_LIB")
	if spec == "" || path == "" {
		t.Skip("FINALLYSHELL_TEST_RDP and FINALLYSHELL_RDP_LIB name no server and library")
	}
	f := strings.Fields(spec)
	if len(f) != 2 {
		t.Fatalf("FINALLYSHELL_TEST_RDP %q: want host:port user", spec)
	}
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	t.Log(Version())
	host, port, _ := strings.Cut(f[0], ":")
	var err error
	o := Options{Host: host, User: f[1], Password: os.Getenv("FINALLYSHELL_TEST_RDP_PASSWORD"), Width: 1024, Height: 768, Clipboard: true, Timeout: 10 * time.Second}
	if port != "" {
		if o.Port, err = strconv.Atoi(port); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("FINALLYSHELL_TEST_RDP_OPENH264") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if o.OpenH264, err = FetchOpenH264(ctx); err != nil {
			t.Fatal(err)
		}
	}
	o.NoGraphics = os.Getenv("FINALLYSHELL_TEST_RDP_NO_GRAPHICS") == "1"
	s, err := Connect(o)
	if err != nil {
		t.Fatal("connect:", err)
	}
	defer s.Close()
	sum := s.CertSHA256()
	t.Log("certificate SHA-256", hex.EncodeToString(sum[:]))
	if err := s.Login(); err != nil {
		t.Fatal("login:", err)
	}
	w, h := s.Size()
	t.Logf("desktop %dx%d", w, h)
	if w == 0 || h == 0 {
		t.Fatal("no desktop size")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	updates := 0
	poll := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); {
			ev, err := s.Poll(50 * time.Millisecond)
			if err != nil {
				t.Fatal("poll:", err)
			}
			if ev&Ended != 0 {
				t.Fatal("the session ended")
			}
			if ev&Resized != 0 {
				w, h := s.Size()
				t.Logf("resized to %dx%d", w, h)
				img = image.NewRGBA(image.Rect(0, 0, w, h))
			}
			if ev&Clipboard != 0 {
				text, _ := s.RemoteClipboard()
				t.Logf("server clipboard: %d bytes", len(text))
			}
			if ev&Updated != 0 {
				r, err := s.Copy(img)
				if err != nil {
					t.Fatal("copy:", err)
				}
				if !r.Empty() {
					updates++
				}
			}
		}
	}
	poll(4 * time.Second)
	if updates == 0 {
		t.Fatal("no picture in 4 s")
	}
	before := updates
	if os.Getenv("FINALLYSHELL_TEST_RDP_TYPE") == "1" {
		// Click into the terminal xterm shows and type, as the test server
		// starts one.
		s.MouseMove(200, 120)
		s.MouseButton(ButtonLeft, true)
		s.MouseButton(ButtonLeft, false)
		poll(500 * time.Millisecond)
		// "echo hi" by scancode, then by character: servers take either.
		for _, sc := range []uint16{0x12, 0x2E, 0x23, 0x18, 0x39, 0x23, 0x17, 0x39} {
			s.Key(sc, true)
			s.Key(sc, false)
		}
		for _, r := range "unicode" {
			s.Unicode(r, true)
			s.Unicode(r, false)
		}
		s.Key(0x1C, true) // Enter
		s.Key(0x1C, false)
	}
	poll(2 * time.Second)
	t.Logf("%d updates, %d after typing, graphics %d", updates, updates-before, s.Graphics())
	if expect := os.Getenv("FINALLYSHELL_TEST_RDP_GRAPHICS"); expect != "" {
		want, ok := map[string]Graphics{"bitmaps": Bitmaps, "egfx": GraphicsPipeline, "avc420": H264, "avc444": H264FullColor}[expect]
		if !ok || s.Graphics() != want {
			t.Errorf("graphics %d, want %s", s.Graphics(), expect)
		}
	}
	if os.Getenv("FINALLYSHELL_TEST_RDP_RESIZE") == "1" {
		for _, size := range [][2]int{{1280, 720}, {1024, 768}, {1280, 720}} {
			s.Resize(size[0], size[1])
			poll(4 * time.Second)
			if w, h := s.Size(); w != size[0] || h != size[1] {
				t.Fatalf("after Resize(%d, %d) the desktop is %dx%d", size[0], size[1], w, h)
			}
			visible := false
			for i := 0; i < len(img.Pix); i += 4 {
				if img.Pix[i]|img.Pix[i+1]|img.Pix[i+2] != 0 {
					visible = true
					break
				}
			}
			if !visible {
				t.Fatalf("the desktop did not repaint after resizing to %dx%d", size[0], size[1])
			}
		}
	}

	if dir := os.Getenv("SHOT_DIR"); dir != "" {
		out, err := os.Create(filepath.Join(dir, "rdp.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		// The desktop has no alpha: show it opaque.
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
		if err := png.Encode(out, img); err != nil {
			t.Fatal(err)
		}
	}
}
