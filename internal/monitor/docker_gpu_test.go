package monitor

import (
	"strings"
	"testing"
)

func TestDockerGPUParse(t *testing.T) {
	output := `---finally-gpu:devices---
0, NVIDIA RTX 4090, 550.54.14, 24564, 8192, 16372, 63, 24, 56, 35, 142.80, 450.00, 2520, 10501
1, "NVIDIA Device, Lab", 550.54.14, [N/A], [Not Supported], [N/A], [N/A], [Not Supported], 31, [N/A], [Not Supported], 75, 210, 405
---finally-gpu:processes---
301, /usr/bin/python, 8192
302, "worker, one", [N/A]
---finally-gpu:header---
| NVIDIA-SMI 550.54.14 Driver Version: 550.54.14 CUDA Version: 12.4 |
---finally-gpu:cdi---
yes
---finally-gpu:runtimes---
{"runc":{"path":"nvidia-only-in-a-value"}}
---finally-gpu:end---
`
	got, err := ParseGPU(strings.ReplaceAll(output, "\n", "\r\n"))
	if err != nil || !got.Toolkit || len(got.GPUs) != 2 || len(got.Processes) != 2 {
		t.Fatalf("GPU state = %+v, %v", got, err)
	}
	first, second := got.GPUs[0], got.GPUs[1]
	if first.CUDA != "12.4" || first.Driver != "550.54.14" || first.MemTotal != 24564 || first.MemFree != 16372 || first.Util != 63 || first.PowerDraw != 142.80 || first.ClockMem != 10501 {
		t.Errorf("GPU 0 = %+v", first)
	}
	if second.Name != "NVIDIA Device, Lab" || second.MemTotalKnown || second.MemUsedKnown || second.MemFree != -1 || second.Util != -1 || second.MemUtil != -1 || second.Fan != -1 || second.PowerDraw != -1 {
		t.Errorf("GPU 1 = %+v", second)
	}
	if got.Processes[0].PID != 301 || got.Processes[0].UsedMiB != 8192 || got.Processes[1].Name != "worker, one" || got.Processes[1].MemoryKnown {
		t.Errorf("processes = %+v", got.Processes)
	}

	for _, tc := range []struct {
		name, out     string
		toolkit, fail bool
	}{
		{"no driver", "---finally-gpu:end---\n", false, false},
		{"runtime available", "---finally-gpu:runtimes---\n{\"nvidia\":{}}\n---finally-gpu:end---", true, false},
		{"runtime key only", "---finally-gpu:runtimes---\n{\"runc\":{\"path\":\"nvidia\"}}\n---finally-gpu:end---", false, false},
		{"truncated", "---finally-gpu:devices---\n", false, true},
		{"bad row", "---finally-gpu:devices---\n0, bogus\n---finally-gpu:end---", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, err := ParseGPU(tc.out)
			if (err != nil) != tc.fail || state.Toolkit != tc.toolkit || len(state.GPUs) != 0 {
				t.Fatalf("GPU state = %+v, %v", state, err)
			}
		})
	}
}

func TestDockerGPUScript(t *testing.T) {
	for _, word := range []string{"command -v nvidia-smi", "'--query-compute-apps=pid,process_name,used_memory'", "'--format=csv,noheader,nounits'", "docker 'info' '--format' '{{json .Runtimes}}'", "'/etc/cdi/nvidia.yaml'"} {
		if !strings.Contains(GPUScript(), word) {
			t.Errorf("missing %q in GPU script", word)
		}
	}
	if !strings.Contains((DockerCmd{Tool: "docker", Sudo: true}).GPUScript(), "sudo -n docker 'info'") {
		t.Fatal("GPU script did not keep the engine's sudo access")
	}
	if strings.Contains((DockerCmd{Tool: "podman"}).GPUScript(), "'info'") {
		t.Fatal("Podman ran Docker runtime detection")
	}
}
