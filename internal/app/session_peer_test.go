package app

import (
	"testing"

	"finallyshell/internal/config"
)

func TestCanceledConnectionCannotPublishHostKeyOrFailure(t *testing.T) {
	a, platform := testApp(t)
	server := startJumpSSH(t)
	s := newSession(&config.Host{ID: config.NewHostID(), Addr: server.host, Port: server.port, User: "test", Auth: config.AuthPassword})
	a.connect(s, "synthetic-unused")
	question := readOnlyQueryReceive(t, platform.posts)
	s.disconnect()
	s.status = statusClosed
	question()
	failure := readOnlyQueryReceive(t, platform.posts)
	failure()
	if s.hostKeyQ != nil || s.status != statusClosed || s.err != nil {
		t.Fatal("a canceled connection published an obsolete question or failure")
	}
}
