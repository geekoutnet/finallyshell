package monitor

import (
	"strings"
	"testing"
)

const nginxStubStatusFixture = "Active connections: 7 \nserver accepts handled requests\n 101 99 300 \nReading: 1 Writing: 2 Waiting: 4 \n"

func TestParseNginxStubStatus(t *testing.T) {
	const max = ^uint64(0)
	cases := []struct {
		name string
		text string
		want NginxStubStatus
	}{
		{
			name: "official format",
			text: nginxStubStatusFixture,
			want: NginxStubStatus{Active: 7, Accepts: 101, Handled: 99, Requests: 300, Reading: 1, Writing: 2, Waiting: 4},
		},
		{
			name: "CRLF and horizontal whitespace",
			text: " \tActive\tconnections:\t0\r\n\tserver  accepts\thandled   requests \r\n\t0\t0  0\t\r\n Reading:\t0\tWriting:  0  Waiting:\t0\r\n",
		},
		{
			name: "maximum counters and independent values",
			text: "Active connections: 0\nserver accepts handled requests\n0 18446744073709551615 1\nReading: 18446744073709551615 Writing: 2 Waiting: 3\n",
			want: NginxStubStatus{Handled: max, Requests: 1, Reading: max, Writing: 2, Waiting: 3},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseNginxStubStatus(tt.text)
			if err != nil || got != tt.want {
				t.Fatalf("ParseNginxStubStatus() = %+v, %v; want %+v, nil", got, err, tt.want)
			}
		})
	}
}

func TestParseNginxStubStatusRejectsTruncated(t *testing.T) {
	text := strings.Replace(nginxStubStatusFixture, "Waiting: 4 ", "Waiting: 456", 1)
	for end := range text {
		got, err := ParseNginxStubStatus(text[:end])
		if err == nil || got != (NginxStubStatus{}) {
			t.Fatalf("accepted or returned partial counters for prefix of %d bytes", end)
		}
	}
}

func TestParseNginxStubStatusRejectsMalformed(t *testing.T) {
	const marker = "untrusted-test-marker"
	const overflow = "18446744073709551616"
	cases := []struct{ name, text string }{
		{"duplicate record", nginxStubStatusFixture + nginxStubStatusFixture},
		{"duplicate header", strings.Replace(nginxStubStatusFixture, " 101 99 300 ", "server accepts handled requests", 1)},
		{"extra line", nginxStubStatusFixture + marker + "\n"},
		{"extra blank line", nginxStubStatusFixture + "\t\r\n"},
		{"leading blank line", "\n" + nginxStubStatusFixture},
		{"blank counts line", strings.Replace(nginxStubStatusFixture, " 101 99 300 ", "", 1)},
		{"swapped header labels", strings.Replace(nginxStubStatusFixture, "accepts handled", "handled accepts", 1)},
		{"missing counter", strings.Replace(nginxStubStatusFixture, "101 99 300", "101 99", 1)},
		{"extra counter", strings.Replace(nginxStubStatusFixture, "101 99 300", "101 99 300 4", 1)},
		{"duplicate label", strings.Replace(nginxStubStatusFixture, "Waiting:", "Writing:", 1)},
		{"extra label", strings.Replace(nginxStubStatusFixture, "Waiting: 4", "Waiting: 4 Other: 9", 1)},
		{"bare CR", strings.Replace(nginxStubStatusFixture, "\n", "\r", 1)},
		{"unicode space", strings.Replace(nginxStubStatusFixture, "Reading: 1", "Reading: 1", 1)},
		{"nondecimal", strings.Replace(nginxStubStatusFixture, "101", "0x65", 1)},
		{"negative", strings.Replace(nginxStubStatusFixture, "101", "-1", 1)},
		{"plus sign", strings.Replace(nginxStubStatusFixture, "101", "+101", 1)},
		{"fraction", strings.Replace(nginxStubStatusFixture, "101", "1.01", 1)},
		{"non-ASCII digits", strings.Replace(nginxStubStatusFixture, "101", "١٠١", 1)},
		{"trailing text after number", strings.Replace(nginxStubStatusFixture, "Waiting: 4", "Waiting: 4"+marker, 1)},
		{"overflow", strings.Replace(nginxStubStatusFixture, "Waiting: 4", "Waiting: "+overflow, 1)},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseNginxStubStatus(tt.text)
			if err == nil || got != (NginxStubStatus{}) {
				t.Fatal("expected an error and no counters")
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), overflow) {
				t.Fatal("error contains part of the raw response")
			}
		})
	}
}

func TestParseNginxStubStatusSizeLimit(t *testing.T) {
	const limit = 1024
	crlf := strings.ReplaceAll(nginxStubStatusFixture, "\n", "\r\n")
	text := strings.Repeat(" ", limit-len(crlf)) + crlf
	if _, err := ParseNginxStubStatus(text); err != nil {
		t.Fatalf("response at the limit was rejected: %v", err)
	}
	if got, err := ParseNginxStubStatus("\t" + text); err == nil || got != (NginxStubStatus{}) {
		t.Fatal("accepted or returned counters for response over the byte limit")
	}
}
