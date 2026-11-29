package app

import (
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/rdp"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func TestFreeRDPInstallCommand(t *testing.T) {
	for _, tc := range []struct{ release, want string }{
		{"ID=ubuntu\nVERSION_ID=\"22.04\"", "sudo apt install freerdp2-x11"},
		{"ID=ubuntu\nVERSION_ID=\"24.04\"", "sudo apt install freerdp2-x11"},
		{"ID=debian\nVERSION_ID=12", "sudo apt install freerdp2-x11"},
		{"ID=debian\nVERSION_ID=13", "sudo apt install freerdp3-x11"},
		{"ID=fedora", "sudo dnf install freerdp"},
		{"ID='arch'", "sudo pacman -S freerdp"},
		{"ID=opensuse-tumbleweed", "sudo zypper install freerdp"},
		{"ID=debian\nVERSION_ID=", ""},
		{"ID=unknown\nID_LIKE=debian\nVERSION_ID=13", ""},
		{"ID=unknown; reboot", ""},
	} {
		if got := freeRDPInstallCommand(tc.release); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.release, got, tc.want)
		}
	}
}

func TestFreeRDPFallbackCopiesInstallCommand(t *testing.T) {
	a, p := testApp(t)
	useRDPGOOS(t, "linux")
	useRDPLibrary(t, nil)
	old := localFreeRDPInstallCommand
	localFreeRDPInstallCommand = func() string { return "sudo apt install freerdp3-x11" }
	t.Cleanup(func() { localFreeRDPInstallCommand = old })
	fakeRDPClient(a).err = rdp.ErrNoClient
	h := &config.Host{ID: config.NewHostID(), Kind: config.KindRDP, Addr: "192.0.2.10", User: "alice",
		RDP: &config.RDPConfig{Drives: "*", Windowed: true}}
	a.launchRDP(h, rdp.Request{Host: h}, nil)
	kind := rdpWindowKind(h.ID)
	defer a.closeWindow(kind)
	tt := p.show(t, kind)
	if !tt.HasText(locales.RdpBuiltinFallback("FreeRDP")) {
		t.Fatalf("no FreeRDP fallback message: %q", tt.Texts())
	}
	assertFreeRDPCopy(t, tt)
	saveShot(t, tt, "rdp-freerdp-fallback-en.png")
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText(locales.RdpBuiltinFallback("FreeRDP")) {
		t.Fatalf("no localized fallback message: %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-freerdp-fallback-zh.png")
}

func assertFreeRDPCopy(t *testing.T, tt *ui.Tester) {
	t.Helper()
	const command = "sudo apt install freerdp3-x11"
	if !tt.HasText(command) {
		t.Fatalf("no install command: %q", tt.Texts())
	}
	if err := tt.Click(locales.Copy()); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != command {
		t.Fatalf("clipboard: got %q, want %q", got, command)
	}
}
