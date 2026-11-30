package monitor

import (
	"context"
	"testing"
	"time"
)

// This checks the live procfs half of the history import protocol. The
// fixture startup is not issued a production witness or a write capability.
func TestNginxStartupIdentityLive(t *testing.T) {
	box := newNginxInstanceFixtureBox(t)
	instances := startNginxInstanceFixture(t, box)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for i, instance := range instances {
		decoy := instances[1-i]
		read := func(ctx context.Context, script string) (string, string, error) {
			return box.read(ctx, decoy.withPath(script))
		}
		got, err := ReadNginxStartupIdentity(ctx, read, instance.Process)
		if err != nil || got.NginxProcess != instance.Process || got.BootID == "" || got.ExecutableInode == 0 {
			t.Fatalf("live procfs did not match fixture %d: %v", i, err)
		}
		mismatched := instance.Process
		mismatched.Executable = decoy.Executable
		if _, err := ReadNginxStartupIdentity(ctx, read, mismatched); err == nil {
			t.Fatal("the other executable identity was accepted")
		}
	}
}
