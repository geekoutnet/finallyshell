package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"golang.org/x/crypto/ssh"
)

type dockerOverviewInfo struct {
	Kernel     string
	Registries int
}

func dockerOverviewInfoScript(cmd monitor.DockerCmd) string {
	format := `{"kernel":{{json .KernelVersion}},"registries":{{len .RegistryConfig.IndexConfigs}}}`
	if cmd.Tool == "podman" {
		format = `{"kernel":{{json .Host.Kernel}},"registries":0}`
	}
	return cmd.Line("info", "--format", format) + "\n"
}

func parseDockerOverviewInfo(out string) (dockerOverviewInfo, error) {
	var info dockerOverviewInfo
	err := json.Unmarshal([]byte(out), &info)
	return info, err
}

func dockerOverviewEventsScript(cmd monitor.DockerCmd) string {
	if cmd.Tool == "podman" {
		return cmd.Line("events", "--since", "30m", "--stream=false", "--format", "json") + "\n"
	}
	return cmd.Line("events", "--since", "30m", "--until", "0s", "--format", "{{json .}}") + "\n"
}

func parseDockerOverviewEvents(out string) ([]monitor.DockerEvent, error) {
	var events []monitor.DockerEvent
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if e, ok := monitor.ParseDockerEvent(line); ok {
			events = append(events, e)
		} else {
			return nil, monitor.ErrScriptOutput
		}
	}
	slices.SortStableFunc(events, func(a, b monitor.DockerEvent) int { return b.Time.Compare(a.Time) })
	return events[:min(len(events), 6)], nil
}

func dockerOverviewStatsScript(cmd monitor.DockerCmd) string {
	return "export LC_ALL=C\n" + cmd.Line("stats", "--no-stream", "--no-trunc", "--format", "{{json .}}") + "\n"
}

type dockerOverviewStat struct {
	id, name string
	cpu      float64
	memory   uint64
}

type dockerOverviewStats struct {
	rows   []dockerOverviewStat
	cpu    float64
	memory uint64
}

func parseDockerOverviewStats(out string) (dockerOverviewStats, error) {
	type sample struct {
		ID, Container, Name, CPU, CPUPerc, MemUsage string
		PodmanCPU                                   string `json:"cpu_percent"`
		PodmanMemory                                string `json:"mem_usage"`
	}
	var stats dockerOverviewStats
	var rows []sample
	out = strings.TrimSpace(out)
	if strings.HasPrefix(out, "[") {
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			return stats, err
		}
	} else {
		decoder := json.NewDecoder(strings.NewReader(out))
		for {
			var row sample
			err := decoder.Decode(&row)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return stats, err
			}
			rows = append(rows, row)
		}
	}
	seen := map[string]bool{}
	for _, row := range rows {
		id := cmp.Or(row.ID, row.Container)
		if id == "" || id == "--" {
			id = row.Name
		}
		if !monitor.ValidName(id) || seen[id] {
			continue
		}
		seen[id] = true
		cpu, _ := strconv.ParseFloat(strings.TrimSuffix(cmp.Or(row.CPUPerc, row.CPU, row.PodmanCPU), "%"), 64)
		if math.IsNaN(cpu) || math.IsInf(cpu, 0) || cpu < 0 {
			cpu = 0
		}
		used, _, _ := strings.Cut(cmp.Or(row.MemUsage, row.PodmanMemory), "/")
		memory := monitor.ParseSize(strings.TrimSpace(used))
		stats.rows = append(stats.rows, dockerOverviewStat{id, cmp.Or(row.Name, id[:min(12, len(id))]), cpu, memory})
		stats.cpu += cpu
		stats.memory += memory
	}
	return stats, nil
}

func dockerOverviewError(err error) string {
	if errors.Is(err, monitor.ErrScriptOutput) {
		return locales.DockerOvInvalidOutput()
	}
	if err != nil {
		return locales.DockerFailed(describeSysInfoError(err))
	}
	return ""
}

func (stats dockerOverviewStats) top(memory bool) []dockerOverviewStat {
	rows := slices.Clone(stats.rows)
	slices.SortFunc(rows, func(a, b dockerOverviewStat) int {
		order := cmp.Compare(b.cpu, a.cpu)
		if memory {
			order = cmp.Compare(b.memory, a.memory)
		}
		return cmp.Or(order, cmp.Compare(a.name, b.name), cmp.Compare(a.id, b.id))
	})
	return rows[:min(len(rows), 4)]
}

// The shared polling code stops unseen panels after each frame. Bind each
// command to the connection as well, so disconnect also cancels in-flight I/O.
func overviewPoll[T any](a *App, s *Session, poll *sessionPoll, every time.Duration, timedStats bool, script string, parse func(string) (T, error), apply func(T, error)) {
	if !resourceTarget(s).available() {
		a.stopPoll(poll)
		return
	}
	delay := every
	if timedStats {
		// docker stats takes its own samples before it returns. Schedule from
		// the start of that command to avoid adding its runtime to the interval.
		delay = 0
	}
	a.keepPolling(poll, s, delay, func() pollRead {
		run := a.dockerExec(s, monitor.RunDockerProgress, nil, false).command
		life := resourceContext(s)
		var next time.Time
		return func(parent context.Context, client *ssh.Client) func() {
			if timedStats {
				if wait := time.Until(next); wait > 0 {
					timer := time.NewTimer(wait)
					defer timer.Stop()
					select {
					case <-timer.C:
					case <-parent.Done():
						return nil
					}
				}
				next = time.Now().Add(every)
			}
			ctx, cancel := context.WithTimeout(parent, 10*time.Second)
			defer cancel()
			stop := context.AfterFunc(life, cancel)
			defer stop()
			out, err := run(ctx, client, script, nil)
			var rows T
			if err != nil {
				if message := strings.TrimSpace(out); message != "" {
					err = fmt.Errorf("%w: %s", err, message)
				}
			} else if rows, err = parse(out); err != nil {
				err = monitor.ErrScriptOutput
			}
			return func() {
				if life.Err() == nil && s.client == client {
					apply(rows, err)
				}
			}
		}
	})
}
