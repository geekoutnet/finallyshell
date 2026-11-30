package monitor

import (
	"errors"
	"regexp"
	"strings"
)

// NginxBuildSupport describes configure-time evidence, not runtime availability.
type NginxBuildSupport string

const (
	NginxBuildUnknown  NginxBuildSupport = "unknown"
	NginxBuildStatic   NginxBuildSupport = "static"
	NginxBuildDynamic  NginxBuildSupport = "dynamic"
	NginxBuildDisabled NginxBuildSupport = "disabled"
)

// NginxBuild records a version banner and a whitelist of module build evidence.
type NginxBuild struct {
	Product, Version string
	support          map[string]NginxBuildSupport
}

// Support returns unknown for absent, conflicting, or unrecognized evidence.
func (build NginxBuild) Support(name string) NginxBuildSupport {
	if support, ok := build.support[name]; ok {
		return support
	}
	return NginxBuildUnknown
}

var (
	nginxBuildVersion = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+){2,3})(?:[ \t]*\([^()\x00-\x1f\x7f]*\))?$`)
	errNginxBuild     = errors.New("incomplete or unsupported nginx build output")
	errNginxBuildArgs = errors.New("malformed nginx configure arguments")
)

// ParseNginxBuild reads previously captured version output. A malformed or
// unterminated configure line (even a partial label) returns the confirmed
// version and an error, discarding all module evidence.
func ParseNginxBuild(text string) (NginxBuild, error) {
	const configureLabel = "configure arguments"
	if len(text) >= procOutputLimit {
		return NginxBuild{}, errNginxBuild
	}
	var banner, tengine NginxBuild
	var support map[string]NginxBuildSupport
	var malformed bool
	for line := range strings.SplitAfterSeq(text, "\n") {
		line, terminated := strings.CutSuffix(line, "\n")
		if !terminated && line != "" && strings.HasPrefix(configureLabel, line) {
			malformed = true
			continue
		}
		line = strings.TrimSuffix(line, "\r")
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch label {
		case configureLabel:
			if !terminated {
				malformed = true
				continue
			}
			next, ok := nginxBuildArguments(value)
			malformed = malformed || !ok
			if support == nil {
				support = next
			} else {
				// If configure lines repeat, only report evidence they all agree on.
				for name, state := range support {
					if next[name] != state {
						delete(support, name)
					}
				}
			}
		case "nginx version", "openresty version", "Tengine version", "tengine version":
			product, version, _ := strings.Cut(strings.Trim(value, " \t"), "/")
			product = strings.ToLower(product)
			if product != "nginx" && product != "openresty" && product != "tengine" {
				return NginxBuild{}, errNginxBuild
			}
			match := nginxBuildVersion.FindStringSubmatch(version)
			if match == nil {
				return NginxBuild{}, errNginxBuild
			}
			target := &banner
			if label != "nginx version" && product+" version" != strings.ToLower(label) {
				return NginxBuild{}, errNginxBuild
			}
			if label == "Tengine version" || label == "tengine version" {
				target = &tengine
			}
			if target.Product != "" && (target.Product != product || target.Version != match[1]) {
				return NginxBuild{}, errNginxBuild
			}
			target.Product, target.Version = product, match[1]
		}
	}
	if tengine.Product != "" {
		// Tengine can print its own version and the upstream nginx version.
		if banner.Product != "" && banner.Product != "nginx" && (banner.Product != tengine.Product || banner.Version != tengine.Version) {
			return NginxBuild{}, errNginxBuild
		}
		banner = tengine
	}
	if banner.Product == "" {
		return NginxBuild{}, errNginxBuild
	}
	banner.Product, banner.Version = strings.Clone(banner.Product), strings.Clone(banner.Version)
	if malformed {
		return banner, errNginxBuildArgs
	}
	banner.support = support
	return banner, nil
}

var nginxBuildSwitches = map[string]struct {
	name  string
	state NginxBuildSupport
}{
	"--with-http_ssl_module":         {"tls", NginxBuildStatic},
	"--with-http_v2_module":          {"http2", NginxBuildStatic},
	"--with-http_v3_module":          {"http3", NginxBuildStatic},
	"--with-stream":                  {"stream", NginxBuildStatic},
	"--with-stream=dynamic":          {"stream", NginxBuildDynamic},
	"--with-mail":                    {"mail", NginxBuildStatic},
	"--with-mail=dynamic":            {"mail", NginxBuildDynamic},
	"--with-http_stub_status_module": {"stub_status", NginxBuildStatic},
	"--without-http_proxy_module":    {"proxy", NginxBuildDisabled},
}

// nginxBuildArguments splits words using quotes and escapes only. It does
// not expand variables, evaluate shell syntax, or retain the raw words.
func nginxBuildArguments(args string) (map[string]NginxBuildSupport, bool) {
	support := make(map[string]NginxBuildSupport)
	var word strings.Builder
	var quote byte
	var withoutHTTP bool
	record := func() {
		arg := word.String()
		if arg == "--without-http" {
			withoutHTTP = true
		} else if flag, ok := nginxBuildSwitches[arg]; ok {
			state := flag.state
			if previous, seen := support[flag.name]; seen && previous != state {
				state = NginxBuildUnknown
			}
			support[flag.name] = state
		}
		word.Reset()
	}
	for i := 0; i < len(args); i++ {
		c := args[i]
		if c == 0 || c == '\r' {
			return nil, false
		}
		if c == '\\' && quote != '\'' {
			if i+1 == len(args) || args[i+1] == 0 || args[i+1] == '\r' {
				return nil, false
			}
			next := args[i+1]
			if quote == 0 || next == '"' || next == '\\' || next == '$' || next == '`' {
				word.WriteByte(next)
				i++
				continue
			}
		}
		// Expansion can contain its own quotes and word boundaries. Reject it
		// rather than treating switches inside it as top-level evidence.
		if quote != '\'' && (c == '`' || c == '$' && i+1 < len(args) && (args[i+1] == '(' || args[i+1] == '{')) {
			return nil, false
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case ' ', '\t':
			record()
		case '\'', '"':
			quote = c
		case ';', '|', '&', '(', ')', '<', '>':
			return nil, false
		default:
			word.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil, false
	}
	record()
	// Disabling the HTTP subsystem overrides module switches in either order.
	if withoutHTTP {
		for _, name := range []string{"tls", "http2", "http3", "stub_status", "proxy"} {
			support[name] = NginxBuildDisabled
		}
	}
	return support, true
}
