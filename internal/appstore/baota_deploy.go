package appstore

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/appstore/baota"
	"finallyshell/internal/monitor"

	"github.com/goccy/go-yaml"
)

var (
	ErrBaotaTemplateMissing = errors.New("BaoTa deployment template is missing")
	ErrBaotaTemplateInvalid = errors.New("BaoTa deployment template is damaged or invalid")
	ErrBaotaIncompatible    = errors.New("BaoTa deployment is incompatible")
)

// Access a BaoTa template requests beyond its own project directory. The
// installer lists these and requires an explicit confirmation.
const (
	BaotaRiskPrivileged    = "privileged"
	BaotaRiskHostNetwork   = "host-network"
	BaotaRiskHostNamespace = "host-namespace"
	BaotaRiskDockerSocket  = "docker-socket"
	BaotaRiskHostPath      = "host-path"
	BaotaRiskCapabilities  = "capabilities"
	BaotaRiskDevices       = "devices"
	BaotaRiskSecurity      = "security-options"
	BaotaRiskGPU           = "gpu"
	BaotaRiskAllInterfaces = "all-interfaces"
)

const baotaComposeFile = "docker-compose.yml"

// BaotaTemplate is a BaoTa template snapshot deployed the way the BaoTa panel
// does: its Compose file and assets are written to the project directory,
// ${APP_PATH} is that directory and the form values go to .env.
type BaotaTemplate struct {
	Compose    string
	Env        []BaotaEnv        // the template's .env, in order
	Files      map[string][]byte // other members, relative to the project directory
	Dirs       []string          // declared data directories, created writable
	Risks      []string          // BaotaRisk* codes
	Networks   []string          // external networks to create before deploying
	HostIP     bool              // ports bind ${HOST_IP}
	Database   bool              // database connection fields are entered by hand
	ServerKeys []string          // parameters defaulting to the server address
}

type BaotaEnv struct{ Key, Value string }

// BaotaReview summarizes the final Compose file for confirmation.
type BaotaReview struct {
	Images   []string
	Bindings []string
	Risks    []string
	Networks []string
}

var (
	baotaServiceName = regexp.MustCompile(`BT_SERVICE_NAME[0-9]*`)
	baotaSecretToken = regexp.MustCompile(`\{\{SECRET_[A-Za-z0-9_]+\}\}`)
	baotaSecretKey   = regexp.MustCompile(`PASS|PWD|SECRET|TOKEN|API_?KEY|CREDENTIAL|PRIVATE_KEY`)
	baotaExpansion   = regexp.MustCompile(`\$\$|\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])([^}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	baotaNamedVolume = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	baotaPortDigits  = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	baotaNumber      = `^[0-9]{1,6}(\.[0-9]{1,3})?$`
)

// Service keys deployed unchanged. The keys handled in baotaAnalyze can raise
// a risk; any other key makes the template unsupported.
var baotaSafeKeys = map[string]bool{
	"image": true, "container_name": true, "restart": true, "command": true, "entrypoint": true, "environment": true,
	"expose": true, "labels": true, "networks": true, "hostname": true, "domainname": true, "healthcheck": true,
	"depends_on": true, "user": true, "working_dir": true, "ulimits": true, "logging": true, "tmpfs": true,
	"stop_grace_period": true, "stop_signal": true, "shm_size": true, "extra_hosts": true, "links": true, "dns": true,
	"dns_search": true, "tty": true, "stdin_open": true, "mem_limit": true, "mem_reservation": true, "memswap_limit": true,
	"cpus": true, "cpu_shares": true, "init": true, "sysctls": true, "platform": true, "pull_policy": true,
	"cap_drop": true, "read_only": true, "volumes_from": true, "oom_score_adj": true, "mac_address": true, "scale": true,
}

var baotaDatabaseKinds = []string{"db_host", "cache_db_host", "database", "mysql_password", "mariadb_password", "pgsql_password"}

func baotaAppID(name string) string { return "baota-" + hex.EncodeToString([]byte(name)) }

func baotaText(text string) Text { return Text{"en": text, "zh-Hans": text} }

// BaotaDeployment builds the installation form for a catalog row and its
// archive snapshot. Archive opening failures are handled by the caller: a
// missing member matches fs.ErrNotExist, damaged ZIP data baota.ErrInvalid.
// Treat the returned App as read-only and render it with RenderBaotaDeployment.
func BaotaDeployment(app baota.App, archive *baota.Archive, source string) (*App, error) {
	if archive == nil {
		return nil, ErrBaotaTemplateMissing
	}
	compose, err := archive.ReadFile(baotaComposeFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrBaotaTemplateMissing
	}
	if err != nil {
		return nil, errors.Join(ErrBaotaTemplateInvalid, err)
	}
	if app.Name == "" || app.ID != baotaAppID(app.Name) {
		return nil, errors.Join(ErrBaotaIncompatible, errors.New("invalid BaoTa catalog identity"))
	}
	tmpl := &BaotaTemplate{Compose: string(compose), Files: make(map[string][]byte)}
	defaults := make(map[string]string)
	switch data, err := archive.ReadFile(EnvFile); {
	case err == nil:
		if tmpl.Env, err = baotaParseEnv(data); err != nil {
			return nil, errors.Join(ErrBaotaIncompatible, err)
		}
		for _, line := range tmpl.Env {
			defaults[line.Key] = line.Value
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, errors.Join(ErrBaotaTemplateInvalid, err)
	}
	for _, name := range archive.Names() {
		base := path.Base(name)
		if name == baotaComposeFile || name == EnvFile || strings.HasPrefix(base, "ico-dkapp_") {
			continue
		}
		if name == ComposeFile || name == ManifestFile || strings.HasPrefix(base, ".finallyshell") || !ValidRelative(name) {
			return nil, errors.Join(ErrBaotaIncompatible, fmt.Errorf("reserved template file %q", name))
		}
		data, err := archive.ReadFile(name)
		if err != nil {
			return nil, errors.Join(ErrBaotaTemplateInvalid, err)
		}
		tmpl.Files[name] = data
	}
	for _, volume := range app.Config.Volumes {
		if volume.Type == "path" && ValidRelative(volume.Name) && tmpl.Files[volume.Name] == nil {
			tmpl.Dirs = append(tmpl.Dirs, volume.Name)
		}
	}
	slices.Sort(tmpl.Dirs)
	versions, err := baotaVersions(app.Config.Versions, cmp.Or(defaults["VERSION"], baotaImageTag(compose), "latest"))
	if err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	params, paths, err := tmpl.params(app.Config, defaults)
	if err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	if err := tmpl.analyze(compose, paths); err != nil {
		return nil, err
	}
	if source = strings.TrimSpace(source); source == "" {
		source = "BaoTa import"
	}
	result := &App{ID: app.ID, Name: cmp.Or(app.Title, app.Name), Category: app.Category, Source: source,
		Description: baotaText(app.Description), Icon: Icon{Lucide: "box", Color: "#52718B"}, Versions: versions,
		Params: params, MultiInstance: true, Compose: tmpl.Compose, BaotaAppName: app.Name, Baota: tmpl}
	for _, p := range params {
		if p.Type == ParamPassword {
			result.Secrets = append(result.Secrets, p.Key)
		}
	}
	return result, nil
}

// ValidateBaotaDeployment checks an App against the original catalog row and
// archive snapshot after it has passed through editable or shared state.
func ValidateBaotaDeployment(candidate *App, row baota.App, archive *baota.Archive, source string) error {
	expected, err := BaotaDeployment(row, archive, source)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(expected, candidate) {
		return errors.Join(ErrBaotaIncompatible, errors.New("converted BaoTa deployment was modified"))
	}
	return nil
}

// baotaImageTag returns the literal tag of the first image, the nominal
// version of a template that declares none.
func baotaImageTag(compose []byte) string {
	for line := range strings.Lines(string(compose)) {
		image, ok := strings.CutPrefix(strings.TrimSpace(line), "image:")
		if !ok {
			continue
		}
		image = strings.Trim(strings.TrimSpace(image), `"'`)
		if colon := strings.LastIndexByte(image, ':'); colon > strings.LastIndexByte(image, '/') && !strings.Contains(image, "$") {
			return image[colon+1:]
		}
		return ""
	}
	return ""
}

func baotaParseEnv(data []byte) ([]BaotaEnv, error) {
	var lines []BaotaEnv
	index := make(map[string]int)
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || !keyPattern.MatchString(key) {
			return nil, fmt.Errorf("unsupported .env line for %q", key)
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if !validEnvValue(value) {
			return nil, fmt.Errorf("unsupported .env value for %s", key)
		}
		if i, ok := index[key]; ok {
			lines[i].Value = value
			continue
		}
		index[key] = len(lines)
		lines = append(lines, BaotaEnv{key, value})
	}
	return lines, nil
}

func baotaVersions(groups []baota.VersionGroup, fallback string) ([]Version, error) {
	var versions []Version
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, tag := range group.Versions {
			if !tagPattern.MatchString(tag) {
				return nil, fmt.Errorf("invalid version %q", tag)
			}
			if !seen[tag] {
				seen[tag] = true
				versions = append(versions, Version{Tag: tag, Default: len(versions) == 0, Upgrade: "manual"})
			}
		}
	}
	if len(versions) == 0 {
		if !tagPattern.MatchString(fallback) {
			return nil, errors.New("no version is declared")
		}
		versions = []Version{{Tag: fallback, Default: true, Upgrade: "manual"}}
	}
	return versions, nil
}

func (t *BaotaTemplate) params(config baota.Config, defaults map[string]string) ([]Param, map[string]bool, error) {
	fields := make(map[string]baota.FormField)
	for _, field := range config.Fields {
		fields[strings.ToUpper(field.Name)] = field
	}
	var params []Param
	paths := make(map[string]bool)
	for _, variable := range config.Env {
		key := strings.ToUpper(variable.Key)
		switch key {
		case "VERSION", "APP_PATH", "HOST_IP", "CONTAINER_NAME":
			continue
		}
		if !keyPattern.MatchString(key) {
			return nil, nil, fmt.Errorf("unsupported env key %q", variable.Key)
		}
		if slices.ContainsFunc(params, func(p Param) bool { return p.Key == key }) {
			return nil, nil, fmt.Errorf("duplicate env key %q", variable.Key)
		}
		field, hasField := fields[key]
		label := cmp.Or(variable.Description, key)
		if hasField && field.Label != "" {
			label = field.Label
		}
		p := Param{Key: key, Type: ParamString, Label: baotaText(label)}
		fallback := variable.Default
		if hasField && field.Default != nil {
			fallback = field.Default
		}
		if value, ok := defaults[key]; ok && fallback == nil {
			fallback = value
		}
		kind := strings.ToLower(strings.TrimSpace(variable.Type))
		switch {
		case kind == "port":
			p.Type, p.Required = ParamPort, true
		case kind == "number":
			p.Pattern, p.Required = baotaNumber, fallback != nil
		case kind == "path":
			p.Type, p.Required = ParamPath, true
			paths[key] = true
		case kind == "checkbox":
			p.Type = ParamBool
		case kind == "domain_host" || kind == "server_ip":
			t.ServerKeys = append(t.ServerKeys, key)
		case kind == "username" || kind == "defaultusername":
		case strings.Contains(kind, "password") || variable.Secret:
			// Template defaults are placeholders; an empty value is generated.
			p.Type, fallback = ParamPassword, nil
		}
		if slices.Contains(baotaDatabaseKinds, kind) {
			t.Database = true
		}
		switch key {
		case "CPUS":
			p.Help = Text{"en": "Cores; 0 means no limit.", "zh-Hans": "核心数，0 为不限制。"}
		case "MEMORY_LIMIT":
			p.Pattern = `^[0-9]{1,7}$`
			p.Help = Text{"en": "MB; 0 means no limit.", "zh-Hans": "单位 MB，0 为不限制。"}
		}
		if fallback != nil && p.Type != ParamPassword {
			p.Default = fmt.Sprint(fallback)
			if p.Type == ParamBool {
				p.Default = strconv.FormatBool(fallback == true || fallback == "true")
			}
		}
		params = append(params, p)
	}
	return params, paths, nil
}

func (t *BaotaTemplate) analyze(data []byte, paths map[string]bool) error {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return errors.Join(ErrBaotaTemplateInvalid, err)
	}
	var issues []error
	risk := func(code string) {
		if !slices.Contains(t.Risks, code) {
			t.Risks = append(t.Risks, code)
		}
	}
	for key, value := range doc {
		switch {
		case key == "services", key == "volumes", key == "version", key == "name", strings.HasPrefix(key, "x-"):
		case key == "networks":
			networks, _ := value.(map[string]any)
			for name, raw := range networks {
				spec, _ := raw.(map[string]any)
				if external, _ := spec["external"].(bool); external {
					if actual, ok := spec["name"].(string); ok && actual != "" {
						name = actual
					}
					if !monitor.ValidName(name) {
						issues = append(issues, fmt.Errorf("external network %q", name))
					} else if !slices.Contains(t.Networks, name) {
						t.Networks = append(t.Networks, name)
					}
				}
			}
		default:
			issues = append(issues, fmt.Errorf("top-level %q is unsupported", key))
		}
	}
	services, _ := doc["services"].(map[string]any)
	if len(services) == 0 {
		issues = append(issues, errors.New("no services"))
	}
	for name, raw := range services {
		service, ok := raw.(map[string]any)
		if !ok {
			issues = append(issues, fmt.Errorf("service %q must be a mapping", name))
			continue
		}
		for key, value := range service {
			switch key {
			case "privileged":
				if baotaTruthy(value) {
					risk(BaotaRiskPrivileged)
				}
			case "cap_add":
				if baotaPresent(value) {
					risk(BaotaRiskCapabilities)
				}
			case "devices", "device_cgroup_rules":
				if baotaPresent(value) {
					risk(BaotaRiskDevices)
				}
			case "security_opt":
				if baotaPresent(value) {
					risk(BaotaRiskSecurity)
				}
			case "runtime", "gpus":
				if baotaPresent(value) {
					risk(BaotaRiskGPU)
				}
			case "network_mode":
				switch mode := fmt.Sprint(value); {
				case mode == "host":
					risk(BaotaRiskHostNetwork)
				case strings.HasPrefix(mode, "container:"):
					risk(BaotaRiskHostNamespace)
				}
			case "pid", "ipc", "uts", "userns_mode", "cgroup", "cgroup_parent":
				if mode := fmt.Sprint(value); mode == "host" || strings.HasPrefix(mode, "container:") || key == "cgroup_parent" && baotaPresent(value) {
					risk(BaotaRiskHostNamespace)
				}
			case "deploy":
				if baotaPresent(baotaLookup(value, "resources", "reservations", "devices")) {
					risk(BaotaRiskGPU)
				}
			case "volumes":
				list, _ := value.([]any)
				for _, item := range list {
					if code := baotaVolume(item, paths); code != "" {
						risk(code)
					}
				}
			case "ports":
				list, _ := value.([]any)
				for _, item := range list {
					if code := t.port(item); code != "" {
						risk(code)
					}
				}
			case "env_file":
				for _, file := range baotaEnvFiles(value) {
					if clean := path.Clean(baotaAppPath(file)); path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
						issues = append(issues, fmt.Errorf("env_file %q is outside the project", file))
					}
				}
			default:
				if !baotaSafeKeys[key] {
					issues = append(issues, fmt.Errorf("service field %q is unsupported", key))
				}
			}
		}
	}
	slices.Sort(t.Risks)
	slices.Sort(t.Networks)
	if len(issues) != 0 {
		return errors.Join(ErrBaotaIncompatible, errors.Join(issues...))
	}
	return nil
}

func (t *BaotaTemplate) port(item any) string {
	host := ""
	switch value := item.(type) {
	case string:
		spec, _, _ := strings.Cut(value, "/")
		parts := baotaSplit(spec)
		if len(parts) != 3 {
			return BaotaRiskAllInterfaces
		}
		host = parts[0]
	case map[string]any:
		host, _ = value["host_ip"].(string)
	default:
		return BaotaRiskAllInterfaces
	}
	switch host {
	case "${HOST_IP}", "$HOST_IP":
		t.HostIP = true
		return ""
	case "127.0.0.1", "localhost", "[::1]", "::1":
		return ""
	}
	return BaotaRiskAllInterfaces
}

// baotaSplit splits Compose short syntax at colons outside ${...}.
func baotaSplit(value string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(value); i++ {
		switch {
		case strings.HasPrefix(value[i:], "${"):
			depth++
			i++
		case value[i] == '}' && depth > 0:
			depth--
		case value[i] == ':' && depth == 0:
			parts = append(parts, value[start:i])
			start = i + 1
		}
	}
	return append(parts, value[start:])
}

func baotaAppPath(value string) string {
	return strings.NewReplacer("${APP_PATH}", ".", "$APP_PATH", ".").Replace(value)
}

func baotaVolume(item any, paths map[string]bool) string {
	var source, mode string
	switch value := item.(type) {
	case string:
		parts := baotaSplit(value)
		if len(parts) < 2 {
			return "" // anonymous volume
		}
		source = parts[0]
		if len(parts) > 2 {
			mode = parts[2]
		}
	case map[string]any:
		kind, _ := value["type"].(string)
		source, _ = value["source"].(string)
		switch kind {
		case "volume", "tmpfs":
			return ""
		case "bind", "":
		default:
			return BaotaRiskHostPath
		}
		if readOnly, _ := value["read_only"].(bool); readOnly {
			mode = "ro"
		}
	default:
		return BaotaRiskHostPath
	}
	if source == "" {
		return ""
	}
	if baotaNamedVolume.MatchString(source) {
		return ""
	}
	local := baotaAppPath(source)
	if strings.Contains(local, "docker.sock") {
		return BaotaRiskDockerSocket
	}
	if local == "." || strings.HasPrefix(local, "./") {
		clean := path.Clean(local)
		if clean != ".." && !strings.HasPrefix(clean, "../") && !strings.Contains(local, "$") {
			return ""
		}
		return BaotaRiskHostPath
	}
	if (local == "/etc/localtime" || local == "/etc/timezone") && slices.Contains(strings.Split(mode, ","), "ro") {
		return ""
	}
	return BaotaRiskHostPath
}

func baotaEnvFiles(value any) []string {
	switch value := value.(type) {
	case string:
		return []string{value}
	case []any:
		var files []string
		for _, item := range value {
			switch item := item.(type) {
			case string:
				files = append(files, item)
			case map[string]any:
				file, _ := item["path"].(string)
				files = append(files, file)
			}
		}
		return files
	}
	return []string{""}
}

func baotaLookup(value any, keys ...string) any {
	for _, key := range keys {
		mapping, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = mapping[key]
	}
	return value
}

func baotaTruthy(value any) bool {
	switch value := value.(type) {
	case bool:
		return value
	case nil:
		return false
	case string:
		return value != "" && value != "false" && value != "0"
	}
	return true
}

func baotaPresent(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case string:
		return value != ""
	case []any:
		return len(value) != 0
	case map[string]any:
		return len(value) != 0
	}
	return true
}

func baotaExpand(value string, values map[string]string) string {
	return baotaExpansion.ReplaceAllStringFunc(value, func(match string) string {
		if match == "$$" {
			return "$"
		}
		sub := baotaExpansion.FindStringSubmatch(match)
		current, set := values[sub[1]+sub[4]]
		switch sub[2] {
		case ":-", ":?":
			if current == "" {
				return sub[3]
			}
		case "-", "?":
			if !set {
				return sub[3]
			}
		case ":+":
			if current != "" {
				return sub[3]
			}
			return ""
		case "+":
			if set {
				return sub[3]
			}
			return ""
		}
		return current
	})
}

func baotaScalar(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func baotaPortNumber(value string) (int, bool) {
	if !baotaPortDigits.MatchString(value) {
		return 0, false
	}
	n, _ := strconv.Atoi(value)
	return n, n <= 65535
}

// RenderBaotaDeployment renders an unchanged App from BaotaDeployment. Deploy
// the same Rendered snapshot shown for confirmation.
func RenderBaotaDeployment(app *App, in Install) (Rendered, error) {
	if app == nil || app.Baota == nil || app.Source == "" || app.BaotaAppName == "" || app.ID != baotaAppID(app.BaotaAppName) || len(app.Versions) == 0 {
		return Rendered{}, ErrBaotaIncompatible
	}
	if in.CustomCompose != "" || in.GPU || len(in.Databases) != 0 || in.Domain != "" ||
		in.CPU != 0 || in.MemoryMB != 0 || in.Timezone != "" {
		return Rendered{}, ErrBaotaIncompatible
	}
	if !monitor.ValidComposeProject(in.Name) || len(in.Name) > 63 {
		return Rendered{}, FieldError{"APP_NAME"}
	}
	if in.Version == "" {
		in.Version = app.DefaultVersion()
	}
	if !VersionAllowed(app, in.Version) {
		return Rendered{}, FieldError{"VERSION"}
	}
	tmpl := app.Baota
	values := make(map[string]string, len(tmpl.Env)+len(app.Params)+4)
	for _, line := range tmpl.Env {
		values[line.Key] = line.Value
	}
	values["APP_NAME"], values["VERSION"], values["CONTAINER_NAME"], values["APP_PATH"], values["HOST_IP"] = in.Name, in.Version, in.Name, ".", "127.0.0.1"
	if in.External {
		values["HOST_IP"] = "0.0.0.0"
	}
	r := Rendered{Compose: []string{ComposeFile}, Files: make(map[string][]byte), Secrets: slices.Clone(app.Secrets), Dirs: slices.Clone(tmpl.Dirs)}
	for _, p := range app.Params {
		value, supplied := in.Values[p.Key]
		if !supplied {
			value = DefaultValue(p)
		}
		if value == "" && p.Type == ParamPassword {
			value = RandomPassword(20)
		}
		if value == "" && slices.Contains(tmpl.ServerKeys, p.Key) {
			value = strings.Trim(in.Server, "[]")
		}
		value, err := validateValue(p, value)
		if err != nil {
			return Rendered{}, err
		}
		if p.Key == "MEMORY_LIMIT" && value != "" && value != "0" {
			value += "M"
		}
		values[p.Key] = value
	}
	for key := range values {
		if baotaSecretKey.MatchString(key) && !slices.Contains(r.Secrets, key) {
			r.Secrets = append(r.Secrets, key)
		}
	}
	slices.Sort(r.Secrets)
	tokens := make(map[string]string)
	expand := func(text string) string {
		text = baotaServiceName.ReplaceAllLiteralString(text, in.Name)
		return baotaSecretToken.ReplaceAllStringFunc(text, func(token string) string {
			if tokens[token] == "" {
				tokens[token] = RandomPassword(20)
			}
			return tokens[token]
		})
	}
	compose := expand(tmpl.Compose)
	for name, data := range tmpl.Files {
		if ext := path.Ext(name); ext == ".yml" || ext == ".yaml" {
			data = []byte(expand(string(data)))
		}
		r.Files[name] = data
	}
	// BaoTa selects the MySQL configuration by major version.
	if _, ok := r.Files["my.cnf"]; !ok && strings.Contains(compose, "/my.cnf") {
		major, _, _ := strings.Cut(in.Version, ".")
		if data, ok := tmpl.Files["my"+major+".cnf"]; ok {
			r.Files["my.cnf"] = data
		}
	}
	// BaoTa's MySQL command passes an option that MySQL 8.4 removed.
	if command := values["COMMAND"]; strings.Contains(command, "--default-authentication-plugin") && baotaMySQL84(in.Version) {
		values["COMMAND"] = strings.Join(slices.DeleteFunc(strings.Fields(command), func(option string) bool {
			return strings.HasPrefix(option, "--default-authentication-plugin")
		}), " ")
		if values["COMMAND"] == "" {
			values["COMMAND"] = "mysqld"
		}
	}
	r.Files[ComposeFile] = []byte(compose)
	review, ports, err := baotaReview(compose, values)
	if err != nil {
		return Rendered{}, err
	}
	review.Risks, review.Networks = slices.Clone(tmpl.Risks), slices.Clone(tmpl.Networks)
	r.Baota, r.Ports, r.Values = review, ports, values
	r.Env, err = EncodeEnv(values)
	return r, err
}

// baotaMySQL84 reports whether a MySQL version is 8.4 or later.
func baotaMySQL84(version string) bool {
	parts := strings.SplitN(version, ".", 3)
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major > 8 || major == 8 && minor >= 4
}

func baotaReview(compose string, values map[string]string) (*BaotaReview, []int, error) {
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
			Ports []any  `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return nil, nil, FieldError{"COMPOSE"}
	}
	review := &BaotaReview{}
	var ports []int
	for _, name := range slices.Sorted(maps.Keys(doc.Services)) {
		service := doc.Services[name]
		if image := baotaExpand(service.Image, values); image != "" && !slices.Contains(review.Images, image) {
			review.Images = append(review.Images, image)
		}
		for _, item := range service.Ports {
			var binding, published string
			switch value := item.(type) {
			case string:
				binding = baotaExpand(value, values)
				spec, _, _ := strings.Cut(binding, "/")
				if parts := strings.Split(spec, ":"); len(parts) >= 2 {
					published = parts[len(parts)-2]
				}
			case map[string]any:
				host := baotaExpand(baotaScalar(value["host_ip"]), values)
				published = baotaExpand(baotaScalar(value["published"]), values)
				binding = strings.TrimPrefix(host+":"+published+":"+baotaScalar(value["target"]), ":")
			default:
				binding = fmt.Sprint(value)
			}
			review.Bindings = append(review.Bindings, binding)
			if n, ok := baotaPortNumber(published); ok && !slices.Contains(ports, n) {
				ports = append(ports, n)
			}
		}
	}
	return review, ports, nil
}
