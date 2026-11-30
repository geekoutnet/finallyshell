package monitor

import (
	"strconv"
	"strings"
	"unicode"
)

func (cmd DockerCmd) CtrTopScript(id string) (string, error) {
	if err := checkRefs([]string{id}); err != nil {
		return "", err
	}
	args := []string{"-eo", "pid,user,pcpu,pmem,etime,args"}
	if cmd.Tool == "podman" {
		args = []string{"pid", "user", "pcpu", "etime", "args"}
	}
	return scriptHead + cmd.Line(append([]string{"top", id}, args...)...) + "\n", nil
}

type CtrProcess struct {
	PID, User, CPU, Memory, Elapsed, Command string
}

func ParseCtrTop(output string, podman bool) ([]CtrProcess, error) {
	var processes []CtrProcess
	columns := 5
	if podman {
		columns--
	}
	header := false
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !header {
			fields := strings.Fields(line)
			if len(fields) != columns+1 || fields[0] != "PID" {
				return nil, ErrScriptOutput
			}
			header = true
			continue
		}
		var fields [5]string
		for i := range columns {
			end := strings.IndexFunc(line, unicode.IsSpace)
			if end < 0 {
				fields[i], line = line, ""
			} else {
				fields[i], line = line[:end], strings.TrimLeftFunc(line[end:], unicode.IsSpace)
			}
			if fields[i] == "" {
				return nil, ErrScriptOutput
			}
		}
		if pid, err := strconv.ParseUint(fields[0], 10, 64); err != nil || pid == 0 {
			return nil, ErrScriptOutput
		}
		process := CtrProcess{PID: fields[0], User: fields[1], CPU: fields[2], Elapsed: fields[columns-1], Command: line}
		if !podman {
			process.Memory = fields[3]
		}
		processes = append(processes, process)
	}
	if !header {
		return nil, ErrScriptOutput
	}
	return processes, nil
}
