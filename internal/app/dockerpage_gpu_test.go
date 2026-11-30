package app

import (
	"strings"
	"testing"
)

func TestDockerGPUToolkitCommands(t *testing.T) {
	for _, tc := range []struct {
		name, script, install string
	}{
		{"apt", dockerGPUApt, "sudo apt-get install -y nvidia-container-toolkit"},
		{"dnf", dockerGPUDnf, "sudo dnf install -y nvidia-container-toolkit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := dockerGPUPaste(tc.script)
			if strings.ContainsAny(line, "\r\n\x1b") || !strings.Contains(line, " && "+tc.install+" && ") || !strings.HasSuffix(line, "sudo systemctl restart docker") {
				t.Fatalf("unexpected terminal input %q", line)
			}
		})
	}
}
