package app

import (
	"slices"
	"strings"
	"sync"

	"finallyshell/internal/appstore"
)

const dockerAppLogMask = "******"

// dockerAppLog shows installation progress with the reviewed secret values
// masked. Output is passed on in whole lines so a value split across chunks
// is still masked.
type dockerAppLog struct {
	mu      sync.Mutex
	report  func(string)
	secrets []string
	pending string
}

func newDockerAppLog(report func(string), rendered appstore.Rendered) *dockerAppLog {
	if report == nil {
		return nil
	}
	log := &dockerAppLog{report: report}
	for _, key := range rendered.Secrets {
		if value := rendered.Values[key]; len(value) >= 4 && !slices.Contains(log.secrets, value) {
			log.secrets = append(log.secrets, value)
		}
	}
	// Mask longer values first when one contains another.
	slices.SortFunc(log.secrets, func(a, b string) int { return len(b) - len(a) })
	return log
}

func (l *dockerAppLog) mask(text string) string {
	for _, secret := range l.secrets {
		text = strings.ReplaceAll(text, secret, dockerAppLogMask)
	}
	return text
}

func (l *dockerAppLog) write(chunk string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending += chunk
	cut := strings.LastIndexAny(l.pending, "\r\n") + 1
	if cut == 0 {
		if len(l.pending) < 4096 {
			return
		}
		cut = len(l.pending)
	}
	l.report(l.mask(l.pending[:cut]))
	l.pending = l.pending[cut:]
}

// writer is the progress callback for a command, or nil without a log.
func (l *dockerAppLog) writer() func(string) {
	if l == nil {
		return nil
	}
	return l.write
}

func (l *dockerAppLog) flush() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending != "" {
		l.report(l.mask(l.pending) + "\n")
		l.pending = ""
	}
}

func (l *dockerAppLog) step(text string) {
	if l == nil {
		return
	}
	l.flush()
	l.report("▶ " + text + "\n")
}
