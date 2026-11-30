package appstore

import (
	"strings"
	"testing"
)

func TestRenderBuiltinDefaults(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	app := catalog.App("redis")
	value := "cash" + "$literal"
	r, err := Render(app, Install{Name: "test-redis", Values: map[string]string{"REDIS_PASSWORD": value}})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"BIND_IP='127.0.0.1'", "CPUS='0'", "MEM_LIMIT='0'", "REDIS_PASSWORD='" + value + "'"} {
		if !strings.Contains(r.Env, line+"\n") {
			t.Error("missing expected dotenv assignment")
		}
	}
	for _, unsafe := range []string{"'", "a\r\nb", "\x00", `a\`} {
		if _, err := Render(app, Install{Name: "test-redis", Values: map[string]string{"REDIS_PASSWORD": unsafe}}); err == nil {
			t.Errorf("accepted %q", unsafe)
		}
	}
	for range 10 {
		if p := RandomPassword(20); len(p) != 20 || strings.ContainsAny(p, "+/=-_") {
			t.Errorf("invalid generated password")
		}
	}
}
