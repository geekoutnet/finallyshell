package app

import "testing"

func TestMihomoManagerOpensFromToolbar(t *testing.T) {
	a, p := testApp(t)
	a.openManager()
	tt := p.show(t, WindowManager)
	if err := tt.Click("Mihomo"); err != nil {
		t.Fatal(err)
	}
	if !a.windowOpen(windowMihomo) {
		t.Fatal("Mihomo window did not open")
	}
	spec := p.windows[windowMihomo].spec
	if spec.Width != 1040 || spec.Height != 640 || spec.MinWidth != 720 || spec.MinHeight != 420 {
		t.Fatalf("unexpected window dimensions: %dx%d, minimum %dx%d", spec.Width, spec.Height, spec.MinWidth, spec.MinHeight)
	}
	a.openMihomoManager()
	if len(p.focused) == 0 || p.focused[len(p.focused)-1] != windowMihomo {
		t.Fatal("reopening did not focus the window")
	}
}
