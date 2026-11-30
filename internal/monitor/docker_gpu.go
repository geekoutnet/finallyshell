package monitor

import (
	"encoding/csv"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// NVIDIA GPUs of a Docker host, for the Docker tab's GPU card and the
// App Store's "Use GPU" option.

// GPU is a GPU nvidia-smi lists.
type GPU struct {
	Index                       int
	Name, Driver, CUDA          string
	MemTotal, MemUsed           uint64 // MiB, availability recorded separately
	MemTotalKnown, MemUsedKnown bool
	MemFree                     int64   // MiB, -1 when not reported
	Util, MemUtil, TempC        int     // -1 when not reported
	Fan                         int     // percent, -1 when not reported
	PowerDraw, PowerLimit       float64 // watts, -1 when not reported
	ClockGr, ClockMem           int     // MHz, -1 when not reported
}

// GPUProcess is a process using a GPU.
type GPUProcess struct {
	PID         int
	Name        string
	UsedMiB     uint64
	MemoryKnown bool
}

// GPUState is what the host has: its GPUs and whether containers can
// use them (the nvidia runtime or a CDI spec).
type GPUState struct {
	GPUs      []GPU
	Processes []GPUProcess
	Toolkit   bool // an NVIDIA runtime or CDI spec was found
}

const gpuMark = "---finally-gpu:"

// GPUScript reads NVIDIA devices and Toolkit availability on a Docker host.
func GPUScript() string { return (DockerCmd{Tool: "docker"}).GPUScript() }

// GPUScript checks the runtime through the same Docker access as the
// dashboard. On Podman it reads the host hardware and CDI spec only.
func (cmd DockerCmd) GPUScript() string {
	script := `export LC_ALL=C
m() { printf '%s\n' '` + gpuMark + `'"$1"'---'; }
if command -v nvidia-smi >/dev/null 2>&1; then
  devices=$(nvidia-smi '--query-gpu=index,name,driver_version,memory.total,memory.used,memory.free,utilization.gpu,utilization.memory,temperature.gpu,fan.speed,power.draw,power.limit,clocks.gr,clocks.mem' '--format=csv,noheader,nounits' 2>/dev/null)
  if [ "$?" -eq 0 ] && [ -n "$devices" ]; then
    m devices; printf '%s\n' "$devices"
    m processes
    nvidia-smi '--query-compute-apps=pid,process_name,used_memory' '--format=csv,noheader,nounits' 2>/dev/null
    m header
    nvidia-smi 2>/dev/null
  fi
fi
m cdi
if [ -f '/etc/cdi/nvidia.yaml' ]; then printf '%s\n' yes; fi
`
	if cmd.Tool != "podman" {
		script += "m runtimes\n" + cmd.Line("info", "--format", "{{json .Runtimes}}") + " 2>/dev/null\n"
	}
	return script + "m end\n"
}

var cudaHeader = regexp.MustCompile(`CUDA Version:\s*([0-9]+(?:\.[0-9]+)*)`)

// ParseGPU parses GPUScript's output.
func ParseGPU(out string) (GPUState, error) {
	var state GPUState
	sections := make(map[string]string)
	name := ""
	var block strings.Builder
	for line := range strings.SplitSeq(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if marker, ok := strings.CutPrefix(line, gpuMark); ok && strings.HasSuffix(marker, "---") {
			sections[name] = strings.TrimSpace(block.String())
			name = strings.TrimSuffix(marker, "---")
			block.Reset()
		} else {
			block.WriteString(line)
			block.WriteByte('\n')
		}
	}
	sections[name] = strings.TrimSpace(block.String())
	if _, ok := sections["end"]; !ok {
		return state, ErrScriptOutput
	}
	var runtimes map[string]json.RawMessage
	if input := sections["runtimes"]; input != "" {
		if err := json.Unmarshal([]byte(input), &runtimes); err != nil {
			return state, err
		}
	}
	_, runtime := runtimes["nvidia"]
	state.Toolkit = runtime || sections["cdi"] == "yes"
	var cuda string
	if match := cudaHeader.FindStringSubmatch(sections["header"]); len(match) > 0 {
		cuda = match[1]
	}
	devices, err := gpuCSV(sections["devices"], 14)
	if err != nil {
		return state, err
	}
	for _, row := range devices {
		index := gpuInt(row[0])
		if index < 0 {
			return state, ErrScriptOutput
		}
		total, used := gpuInt(row[3]), gpuInt(row[4])
		state.GPUs = append(state.GPUs, GPU{
			Index: int(index), Name: row[1], Driver: row[2], CUDA: cuda,
			MemTotal: uint64(max(0, total)), MemUsed: uint64(max(0, used)), MemFree: gpuInt(row[5]),
			MemTotalKnown: total >= 0, MemUsedKnown: used >= 0,
			Util: int(gpuInt(row[6])), MemUtil: int(gpuInt(row[7])), TempC: int(gpuInt(row[8])), Fan: int(gpuInt(row[9])),
			PowerDraw: gpuFloat(row[10]), PowerLimit: gpuFloat(row[11]), ClockGr: int(gpuInt(row[12])), ClockMem: int(gpuInt(row[13])),
		})
	}
	processes, err := gpuCSV(sections["processes"], 3)
	if err != nil {
		return state, err
	}
	for _, row := range processes {
		pid, used := gpuInt(row[0]), gpuInt(row[2])
		if pid < 0 {
			return state, ErrScriptOutput
		}
		state.Processes = append(state.Processes, GPUProcess{PID: int(pid), Name: row[1], UsedMiB: uint64(max(0, used)), MemoryKnown: used >= 0})
	}
	return state, nil
}

func gpuCSV(text string, fields int) ([][]string, error) {
	switch strings.ToLower(text) {
	case "", "no devices were found", "no running processes found":
		return nil, nil
	}
	reader := csv.NewReader(strings.NewReader(text))
	reader.FieldsPerRecord, reader.TrimLeadingSpace = fields, true
	rows, err := reader.ReadAll()
	for _, row := range rows {
		for i, field := range row {
			row[i] = strings.TrimSpace(field)
		}
	}
	return rows, err
}

func gpuInt(text string) int64 {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func gpuFloat(text string) float64 {
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return -1
	}
	return n
}
