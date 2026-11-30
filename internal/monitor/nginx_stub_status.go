package monitor

import (
	"errors"
	"regexp"
	"strconv"
)

// NginxStubStatus contains only the raw counts in a status response, not
// evidence that a particular instance supports or has enabled the module.
// Nginx samples the values independently, so they need not agree in a snapshot.
type NginxStubStatus struct {
	Active, Accepts, Handled, Requests uint64
	Reading, Writing, Waiting          uint64
}

const nginxStubStatusMaxBytes = 1024

var (
	nginxStubStatusPattern = regexp.MustCompile(
		`\A[ \t]*Active[ \t]+connections:[ \t]+([0-9]+)[ \t]*\r?\n` +
			`[ \t]*server[ \t]+accepts[ \t]+handled[ \t]+requests[ \t]*\r?\n` +
			`[ \t]*([0-9]+)[ \t]+([0-9]+)[ \t]+([0-9]+)[ \t]*\r?\n` +
			`[ \t]*Reading:[ \t]+([0-9]+)[ \t]+Writing:[ \t]+([0-9]+)[ \t]+Waiting:[ \t]+([0-9]+)[ \t]*\r?\n\z`,
	)
	errNginxStubStatus     = errors.New("invalid nginx stub_status response")
	errNginxStubStatusSize = errors.New("nginx stub_status response exceeds size limit")
)

// ParseNginxStubStatus parses an already captured, complete stub_status body.
// Each line must end in LF or CRLF, including the last, so a cut-off final
// number cannot look like a complete counter. Errors never include the body.
func ParseNginxStubStatus(text string) (NginxStubStatus, error) {
	if len(text) > nginxStubStatusMaxBytes {
		return NginxStubStatus{}, errNginxStubStatusSize
	}
	match := nginxStubStatusPattern.FindStringSubmatch(text)
	if match == nil {
		return NginxStubStatus{}, errNginxStubStatus
	}

	var status NginxStubStatus
	counters := [...]*uint64{&status.Active, &status.Accepts, &status.Handled, &status.Requests, &status.Reading, &status.Writing, &status.Waiting}
	for i, counter := range counters {
		value, err := strconv.ParseUint(match[i+1], 10, 64)
		if err != nil {
			return NginxStubStatus{}, errNginxStubStatus
		}
		*counter = value
	}
	return status, nil
}
