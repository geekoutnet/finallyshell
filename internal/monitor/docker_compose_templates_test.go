package monitor

import (
	"slices"
	"strings"
	"testing"
)

func TestComposeTemplateScan(t *testing.T) {
	if _, err := ComposeScanScript("/", true); err == nil {
		t.Fatal("root scan accepted")
	}
	script, err := ComposeScanScript("/srv/it's here", true)
	if err != nil || !strings.Contains(script, `'/srv/it'\''s here'`) || !strings.Contains(script, "-maxdepth 6") {
		t.Fatalf("scan script: %s, %v", script, err)
	}
	files := ParseComposeScan("/srv", "/srv/demo/compose.yaml\x00/srv/invalid\n.yaml\x00/etc/compose.yaml\x00/srv/demo/compose.yaml\x00")
	if !slices.Equal(files, []string{"/srv/demo/compose.yaml"}) {
		t.Fatalf("scan files: %q", files)
	}
}

func TestComposeTemplateCommandKeepsContentOffCommandLine(t *testing.T) {
	cli := ComposeCLI{Flavor: ComposeV2, Engine: DockerCmd{Tool: "docker"}}
	cmd, err := cli.TemplateCommand("services: {}", "SECRET=not-a-command", ComposePull)
	if err != nil || strings.Contains(cmd.Script(), "not-a-command") || !strings.Contains(cmd.Script(), "'pull'") || !strings.Contains(cmd.input, "\n") {
		t.Fatalf("template pull: %q, %v", cmd.Script(), err)
	}
	if _, err := cli.TemplateCommand("services: {}", "", ComposeUp); err == nil {
		t.Fatal("accepted deployment from scratch directory")
	}
}
