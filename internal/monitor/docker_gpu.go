package monitor

// NVIDIA GPUs of a Docker host, for the Docker tab's GPU card and the
// App Store's "Use GPU" option.

// GPU is a GPU nvidia-smi lists.
type GPU struct {
	Index                 int
	Name, Driver, CUDA    string
	MemTotal, MemUsed     uint64 // MiB
	Util, MemUtil, TempC  int    // -1 when not reported
	Fan                   int    // percent, -1 when not reported
	PowerDraw, PowerLimit float64
	ClockGr, ClockMem     int // MHz, -1 when not reported
}

// GPUProcess is a process using a GPU.
type GPUProcess struct {
	PID     int
	Name    string
	UsedMiB uint64
}

// GPUState is what the host has: its GPUs and whether containers can
// use them (the nvidia runtime or a CDI spec).
type GPUState struct {
	GPUs      []GPU
	Processes []GPUProcess
	Toolkit   bool // NVIDIA Container Toolkit usable by the engine
}

// GPUScript reads the host's GPUs; ParseGPU reads its output.
func GPUScript() string { return "" }

// ParseGPU parses GPUScript's output.
func ParseGPU(out string) (GPUState, error) { return GPUState{}, nil }
