package config

import (
	"strings"
	"testing"
)

func TestComposeTemplateValidation(t *testing.T) {
	base := ComposeTemplate{Name: "示例", Compose: "services:\n  web:\n    image: nginx:alpine\n"}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, yaml := range []string{"", "[]", "services: []", "services: [", "services: {}\x00", strings.Repeat("a", ComposeTemplateLimit+1)} {
		bad := base
		bad.Compose = yaml
		if bad.Validate() == nil {
			t.Errorf("accepted invalid YAML (%d bytes)", len(yaml))
		}
	}
}

func TestComposeTemplateStore(t *testing.T) {
	t.Setenv("FINALLYSHELL_DIR", t.TempDir())
	entry := ComposeTemplate{Name: "Example", Compose: "services: {}", Env: "TOKEN=example"}
	got, err := PutComposeTemplate(entry)
	if err != nil || got.ID == "" || got.CreatedAt.IsZero() {
		t.Fatalf("put: %+v, %v", got, err)
	}
	if _, err := PutComposeTemplate(entry); err == nil {
		t.Fatal("duplicate name accepted")
	}
	list, err := LoadComposeTemplates()
	if err != nil || len(list) != 1 || list[0] != got {
		t.Fatalf("load: %+v, %v", list, err)
	}
}
