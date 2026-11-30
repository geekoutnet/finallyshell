package appstore

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"net"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
)

const (
	ComposeFile = "compose.yaml"
	GPUFile     = "compose.gpu.yaml"
	EnvFile     = ".env"
)

type Install struct {
	Name, Version, Timezone, Domain, Server string
	CPU                                     float64
	MemoryMB                                int
	External, GPU                           bool
	Values                                  map[string]string
	CustomCompose                           string
	Databases                               map[int]DatabaseTarget
}

type Rendered struct {
	Env     string
	Compose []string
	Files   map[string][]byte
	Values  map[string]string
	Secrets []string
	Ports   []int
	Dirs    []string // created writable, as BaoTa does for its data directories
	Baota   *BaotaReview
}

// ChangeVersion replaces only VERSION, retaining local comments and layout.
func ChangeVersion(env, tag string) (string, error) {
	if !tagPattern.MatchString(tag) {
		return "", FieldError{"VERSION"}
	}
	if values, err := ParseEnv(env); err != nil || values["VERSION"] == "" {
		return "", FieldError{"VERSION"}
	}
	var out strings.Builder
	for line := range strings.Lines(env) {
		if strings.HasPrefix(line, "VERSION=") {
			ending := ""
			if strings.HasSuffix(line, "\r\n") {
				ending = "\r\n"
			} else if strings.HasSuffix(line, "\n") {
				ending = "\n"
			}
			line = "VERSION='" + tag + "'" + ending
		}
		out.WriteString(line)
	}
	return out.String(), nil
}

type FieldError struct{ Key string }

func (e FieldError) Error() string { return "invalid value for " + e.Key }

// RandomPassword samples from the alphanumeric alphabet without modulo bias.
func RandomPassword(length int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	var buf [32]byte
	out := make([]byte, 0, length)
	for len(out) < length {
		rand.Read(buf[:])
		for _, b := range buf {
			if b < 248 {
				out = append(out, alphabet[int(b)%len(alphabet)])
				if len(out) == length {
					return string(out)
				}
			}
		}
	}
	return string(out)
}

func DefaultValue(p Param) string {
	if p.Default != nil {
		return fmt.Sprint(p.Default)
	}
	switch p.Type {
	case ParamBool:
		return "false"
	case ParamSelect:
		if len(p.Options) != 0 {
			return p.Options[0]
		}
	}
	return ""
}

func VersionAllowed(app *App, tag string) bool {
	return slices.ContainsFunc(app.Versions, func(v Version) bool { return v.Tag == tag })
}

func UpdateAllowed(app *App, from, to string) bool {
	if app == nil || app.BaotaAppName != "" || !VersionAllowed(app, from) || !VersionAllowed(app, to) || from == to {
		return false
	}
	return !slices.ContainsFunc(app.Versions, func(v Version) bool {
		return (v.Tag == from || v.Tag == to) && v.Upgrade == "manual"
	})
}

func Render(app *App, in Install) (Rendered, error) {
	if app != nil && app.BaotaAppName != "" {
		return Rendered{}, ErrBaotaIncompatible
	}
	return render(app, in)
}

func render(app *App, in Install) (Rendered, error) {
	if app == nil || !monitor.ValidComposeProject(in.Name) || len(in.Name) > 63 {
		return Rendered{}, FieldError{"APP_NAME"}
	}
	if in.Version == "" {
		in.Version = app.DefaultVersion()
	}
	if !VersionAllowed(app, in.Version) {
		return Rendered{}, FieldError{"VERSION"}
	}
	if in.CPU < 0 || math.IsNaN(in.CPU) || math.IsInf(in.CPU, 0) {
		return Rendered{}, FieldError{"CPUS"}
	}
	if in.MemoryMB < 0 {
		return Rendered{}, FieldError{"MEM_LIMIT"}
	}
	if in.Timezone == "" {
		in.Timezone = "UTC"
	}
	if !validTimezone.MatchString(in.Timezone) || strings.Contains(in.Timezone, "..") {
		return Rendered{}, FieldError{"TZ"}
	}
	if in.Domain != "" {
		domains, err := certs.NormalizeDomains([]string{in.Domain}, false)
		if err != nil || len(domains) != 1 || strings.Contains(domains[0], "*") {
			return Rendered{}, FieldError{"DOMAIN"}
		}
		in.Domain, in.External = domains[0], false
	}
	r := Rendered{Compose: []string{ComposeFile}, Files: make(map[string][]byte), Secrets: slices.Clone(app.Secrets)}
	if db := app.Database; db != nil && db.Password != "" && !slices.Contains(r.Secrets, db.Password) {
		r.Secrets = append(r.Secrets, db.Password)
	}
	for _, use := range app.Uses {
		if use.Password != "" && !slices.Contains(r.Secrets, use.Password) {
			r.Secrets = append(r.Secrets, use.Password)
		}
	}
	r.Values = map[string]string{
		"APP_NAME": in.Name, "VERSION": in.Version, "APP_NETWORK": AppNetwork, "TZ": in.Timezone,
		"BIND_IP": "127.0.0.1", "CPUS": strconv.FormatFloat(in.CPU, 'f', -1, 64), "MEM_LIMIT": "0",
	}
	if in.External {
		r.Values["BIND_IP"] = "0.0.0.0"
	}
	if in.MemoryMB != 0 {
		r.Values["MEM_LIMIT"] = strconv.Itoa(in.MemoryMB) + "m"
	}
	values, err := databaseValues(app, in)
	if err != nil {
		return Rendered{}, err
	}
	for _, p := range app.Params {
		value, supplied := values[p.Key]
		if !supplied {
			value = DefaultValue(p)
		}
		if p.Type == ParamPassword {
			if !slices.Contains(r.Secrets, p.Key) {
				r.Secrets = append(r.Secrets, p.Key)
			}
			if value == "" && !supplied {
				value = RandomPassword(20)
			}
		}
		if p.Type == ParamURL && value == "" && app.Web != nil && (in.Domain != "" || p.Required && in.Server != "") {
			value = appURL(app, in, values)
		}
		value, err = validateValue(p, value)
		if err != nil {
			return Rendered{}, err
		}
		if p.Type == ParamPort && value != "" && value != "0" && !databasePort(app, in, p.Key) {
			port, _ := strconv.Atoi(value)
			if slices.Contains(r.Ports, port) {
				return Rendered{}, FieldError{p.Key}
			}
			r.Ports = append(r.Ports, port)
		}
		r.Values[p.Key] = value
	}
	compose := app.Compose
	if in.CustomCompose != "" {
		compose = in.CustomCompose
	}
	compose, err = prepareCompose(app, compose, in.Databases, false)
	if err != nil {
		return Rendered{}, err
	}
	r.Files[ComposeFile] = []byte(compose)
	if in.GPU {
		if !app.GPU || app.ComposeGPU == "" {
			return Rendered{}, FieldError{"GPU"}
		}
		gpu, err := prepareCompose(app, app.ComposeGPU, in.Databases, true)
		if err != nil {
			return Rendered{}, err
		}
		r.Compose = append(r.Compose, GPUFile)
		r.Files[GPUFile] = []byte(gpu)
	}
	for file, content := range app.Files {
		if !ValidRelative(file) {
			return Rendered{}, errors.New("invalid application file path")
		}
		r.Files[path.Join("files", file)] = content
	}
	r.Env, err = EncodeEnv(r.Values)
	return r, err
}

var validTimezone = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,100}$`)

func appURL(app *App, in Install, values map[string]string) string {
	if in.Domain != "" {
		return "https://" + in.Domain
	}
	port := values[app.Web.Param]
	if port == "" {
		for _, p := range app.Params {
			if p.Key == app.Web.Param {
				port = DefaultValue(p)
			}
		}
	}
	return "http://" + net.JoinHostPort(strings.Trim(in.Server, "[]"), port)
}

func validateValue(p Param, value string) (string, error) {
	invalid := FieldError{p.Key}
	if !validEnvValue(value) || value == "" && p.Required {
		return "", invalid
	}
	if value == "" {
		return "", nil
	}
	if p.Pattern != "" {
		expression, err := regexp.Compile(p.Pattern)
		if err != nil || !expression.MatchString(value) {
			return "", invalid
		}
	}
	switch p.Type {
	case ParamPort, ParamInt:
		n, err := strconv.Atoi(value)
		if err != nil || p.Type == ParamPort && (n < 1 || n > 65535) && !(n == 0 && !p.Required) ||
			p.Min != nil && n < *p.Min || p.Max != nil && n > *p.Max {
			return "", invalid
		}
		value = strconv.Itoa(n)
	case ParamBool:
		if value != "true" && value != "false" {
			return "", invalid
		}
	case ParamSelect:
		if !slices.Contains(p.Options, value) {
			return "", invalid
		}
	case ParamPath:
		if !path.IsAbs(value) {
			return "", invalid
		}
		value = path.Clean(value)
	case ParamDomain:
		domains, err := certs.NormalizeDomains([]string{value}, false)
		if err != nil || len(domains) != 1 || strings.Contains(domains[0], "*") {
			return "", invalid
		}
		value = domains[0]
	case ParamURL:
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
			return "", invalid
		}
	case ParamEmail:
		address, err := mail.ParseAddress(value)
		if err != nil || address.Address != value {
			return "", invalid
		}
	}
	return value, nil
}

func validEnvValue(s string) bool {
	return !strings.ContainsAny(s, "'\r\n\x00") && !strings.HasSuffix(s, `\`)
}

func EncodeEnv(values map[string]string) (string, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var out strings.Builder
	for _, key := range keys {
		if !keyPattern.MatchString(key) || !validEnvValue(values[key]) {
			return "", FieldError{key}
		}
		fmt.Fprintf(&out, "%s='%s'\n", key, values[key])
	}
	return out.String(), nil
}

// ParseEnv reads the deliberately small dotenv subset produced by EncodeEnv.
func ParseEnv(text string) (map[string]string, error) {
	values := make(map[string]string)
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !keyPattern.MatchString(key) || len(value) < 2 || value[0] != '\'' || value[len(value)-1] != '\'' {
			return nil, errors.New("unsupported application .env syntax")
		}
		value = value[1 : len(value)-1]
		if _, exists := values[key]; exists || !validEnvValue(value) {
			return nil, FieldError{key}
		}
		values[key] = value
	}
	return values, nil
}

func ValidRelative(name string) bool {
	return name != "." && name == path.Clean(name) && !path.IsAbs(name) && name != ".." &&
		!strings.HasPrefix(name, "../") && !strings.ContainsAny(name, "\\:\r\n\x00")
}
