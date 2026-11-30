package mihomo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
)

const maskedValue = "[redacted]"

var diagnosticURL = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*(?:://|%3a%2f%2f)[^\s"'<>\x1b]+`)

// The process and API share one mask. Reload adds values before handing
// a new configuration to mihomo, so earlier and later logs stay safe.
type diagnosticMask struct {
	mu      sync.RWMutex
	values  map[string]struct{}
	replace *strings.Replacer
	hidden  bool
}

func (m *diagnosticMask) add(values []string, hide bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hidden = m.hidden || hide
	if len(values) == 0 {
		return
	}
	if m.values == nil {
		m.values = make(map[string]struct{})
	}
	previous := len(m.values)
	for _, value := range values {
		for _, form := range diagnosticForms(value) {
			m.values[form] = struct{}{}
		}
	}
	if len(m.values) != previous {
		ordered := make([]string, 0, len(m.values))
		for value := range m.values {
			ordered = append(ordered, value)
		}
		sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
		pairs := make([]string, 0, 2*len(ordered))
		for _, value := range ordered {
			pairs = append(pairs, value, maskedValue)
		}
		m.replace = strings.NewReplacer(pairs...)
	}
}

func (m *diagnosticMask) clean(text string, leadingCut bool, extra ...string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.hidden && text != "" {
		return "mihomo diagnostic withheld because configuration could not be read"
	}
	if leadingCut {
		// The truncated first line could begin in the middle of a secret.
		_, text, _ = strings.Cut(text, "\n")
	}
	// Remove entire URLs before individual values, which may occur in a URL.
	text = safeDiagnostic(text)
	for _, value := range extra {
		for _, form := range diagnosticForms(value) {
			text = strings.ReplaceAll(text, form, maskedValue)
		}
	}
	if m.replace != nil {
		text = m.replace.Replace(text)
	}
	return text
}

func diagnosticForms(value string) []string {
	if value == "" {
		return nil
	}
	quoted, _ := json.Marshal(value)
	return []string{value, string(quoted[1 : len(quoted)-1]), url.QueryEscape(value), url.PathEscape(value)}
}

func safeDiagnostic(text string) string {
	return diagnosticURL.ReplaceAllString(text, "[url redacted]")
}

func shortDiagnostic(text string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		text = strings.ReplaceAll(text, home, "~")
	}
	text = strings.TrimSpace(text)
	if len(text) > 4<<10 {
		text = text[len(text)-(4<<10):]
	}
	return text
}

// configDiagnosticSecrets reads the same config passed to the subprocess.
// If its contents cannot be parsed, do not expose the subprocess's raw
// diagnostic since it could echo a line containing credentials.
func configDiagnosticSecrets(path string) ([]string, bool) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	defer file.Close()
	const maxDiagnosticConfig = 32 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxDiagnosticConfig+1))
	if err != nil || len(data) > maxDiagnosticConfig {
		return nil, false
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		if err := yaml.Unmarshal(data, &config); err != nil {
			return nil, false
		}
	}
	var values []string
	collectDiagnosticSecrets(&values, config, false)
	return values, true
}

func collectDiagnosticSecrets(values *[]string, data any, sensitive bool) {
	switch data := data.(type) {
	case map[string]any:
		for key, value := range data {
			collectDiagnosticSecrets(values, value, sensitive || sensitiveConfigKey(key))
		}
	case map[any]any:
		for key, value := range data {
			collectDiagnosticSecrets(values, value, sensitive || sensitiveConfigKey(fmt.Sprint(key)))
		}
	case []any:
		for _, value := range data {
			collectDiagnosticSecrets(values, value, sensitive)
		}
	case string:
		if sensitive && data != "" {
			*values = append(*values, data)
		}
	case int, int64, uint64, float64, bool:
		if sensitive {
			*values = append(*values, fmt.Sprint(data))
		}
	}
}

func sensitiveConfigKey(key string) bool {
	key = strings.ToLower(key)
	switch key {
	case "uuid", "id", "user", "username", "cookie", "headers", "client-id", "pin", "psk", "protocol-param", "obfs-param", "obfs-opts", "reality-opts":
		return true
	}
	for _, part := range []string{"secret", "pass", "pwd", "auth", "token", "key"} {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}
