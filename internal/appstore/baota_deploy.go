package appstore

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/appstore/baota"
	"finallyshell/internal/monitor"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

var (
	ErrBaotaTemplateMissing = errors.New("BaoTa deployment template is missing")
	ErrBaotaTemplateInvalid = errors.New("BaoTa deployment template is damaged or invalid")
	ErrBaotaIncompatible    = errors.New("BaoTa deployment is incompatible")
)

const (
	baotaParamPrefix      = "BAOTA_PARAM_"
	baotaContainerEnvFile = "baota-container.env"
)

var (
	baotaVariable      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	baotaComposeSchema = regexp.MustCompile(`^[23](\.[0-9]+)?$`)
	baotaRepository    = regexp.MustCompile(`^([a-z0-9]+([.-][a-z0-9]+)*(:[1-9][0-9]{0,4})?/)?[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)*$`)
	baotaPortDigits    = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	baotaSecretKey     = regexp.MustCompile(`(?i)pass(word|wd|_?phrase)|secret|credential|token|api_?key|username|(^|_)(pass|pwd|user|account)($|_)`)
)

type baotaCompose[Service any] struct {
	Services map[string]Service `yaml:"services"`
}

type baotaService struct {
	Image       string            `yaml:"image"`
	Ports       []string          `yaml:"ports,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
}

type baotaRenderedService struct {
	Image   string            `yaml:"image"`
	Ports   []string          `yaml:"ports,omitempty"`
	EnvFile []string          `yaml:"env_file,omitempty"`
	Labels  map[string]string `yaml:"labels,omitempty"`
}

// BaotaReview contains the image and published TCP bindings in the final Compose file.
type BaotaReview struct {
	Image    string
	Bindings []string
}

func baotaAppID(name string) string { return "baota-" + hex.EncodeToString([]byte(name)) }

// BaotaDeployment builds an imported installation form from a catalog row and
// its matching bounded archive snapshot. The original row remains browsable on
// every error. Archive opening failures must be handled by the caller: a missing
// member matches fs.ErrNotExist, while damaged ZIP data matches baota.ErrInvalid.
// Treat the returned App as read-only and use RenderBaotaDeployment for review
// and installation.
func BaotaDeployment(app baota.App, archive *baota.Archive, source string) (*App, error) {
	if archive == nil {
		return nil, ErrBaotaTemplateMissing
	}
	data, err := archive.ReadFile("docker-compose.yml")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrBaotaTemplateMissing
	}
	if err != nil {
		return nil, errors.Join(ErrBaotaTemplateInvalid, err)
	}
	if app.Name == "" || app.ID != baotaAppID(app.Name) {
		return nil, errors.Join(ErrBaotaIncompatible, errors.New("invalid BaoTa catalog identity"))
	}
	if err := baotaUnsupportedMetadata(app); err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	name, fields, err := baotaComposeFields(data)
	if err != nil {
		return nil, err
	}
	image, versions, err := baotaImage(fields["image"], app.Config.Versions)
	if err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	form := baotaForm{config: app.Config, params: make(map[string]Param), keys: make(map[string]string)}
	ports, portErr := form.ports(fields["ports"])
	environment, envErr := form.environment(fields["environment"])
	if errors.Is(envErr, ErrBaotaTemplateInvalid) {
		return nil, envErr
	}
	if err := errors.Join(portErr, envErr); err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	compose, err := yaml.Marshal(baotaCompose[baotaService]{Services: map[string]baotaService{
		name: {Image: image, Ports: ports, Environment: environment},
	}})
	if err != nil {
		return nil, errors.Join(ErrBaotaIncompatible, err)
	}
	if source = strings.TrimSpace(source); source == "" {
		source = "BaoTa import"
	}
	result := &App{ID: app.ID, Name: app.Title, Category: app.Category, Source: source,
		Description: baotaText(app.Description), Icon: Icon{Lucide: "box", Color: "#52718B"},
		Versions: versions, Compose: string(compose), BaotaAppName: app.Name}
	if result.Name == "" {
		result.Name = app.Name
	}
	for _, key := range form.order {
		param := form.params[key]
		result.Params = append(result.Params, param)
		if param.Type == ParamPassword {
			result.Secrets = append(result.Secrets, key)
		}
	}
	return result, nil
}

// ValidateBaotaDeployment checks an App against the original catalog row and
// the same archive snapshot before handing it to the installer. Callers can
// use it when the converted App has passed through editable or shared state.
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

// RenderBaotaDeployment renders an unchanged App from BaotaDeployment. Use
// ValidateBaotaDeployment if the App has passed through editable state. Keep
// Compose editing disabled and deploy the same Rendered snapshot shown for
// confirmation. Image tags and port bindings are emitted as literals. Validated
// container environment values are stored in a generated service env_file.
func RenderBaotaDeployment(app *App, in Install) (Rendered, error) {
	if app == nil || app.Source == "" || app.BaotaAppName == "" || app.ID != baotaAppID(app.BaotaAppName) || len(app.Versions) == 0 {
		return Rendered{}, ErrBaotaIncompatible
	}
	if in.CustomCompose != "" || in.GPU || len(in.Databases) != 0 || in.Domain != "" ||
		in.CPU != 0 || in.MemoryMB != 0 || in.Timezone != "" {
		return Rendered{}, ErrBaotaIncompatible
	}
	r, err := render(app, in)
	if err != nil {
		return Rendered{}, err
	}
	var doc baotaCompose[baotaService]
	if err := yaml.UnmarshalWithOptions(r.Files[ComposeFile], &doc, yaml.DisallowUnknownField()); err != nil || len(doc.Services) != 1 {
		return Rendered{}, FieldError{"COMPOSE"}
	}
	final := baotaCompose[baotaRenderedService]{Services: make(map[string]baotaRenderedService, 1)}
	r.Ports = nil // Include fixed publications in the installer's port checks.
	publicParams := make(map[string]bool)
	for name, service := range doc.Services {
		if repository, found := strings.CutSuffix(service.Image, ":${VERSION}"); found {
			service.Image = repository + ":" + r.Values["VERSION"]
		}
		service.Labels[LabelVersion] = r.Values["VERSION"]
		for i, port := range service.Ports {
			host, published, target, ok := baotaPortParts(port)
			if !ok {
				return Rendered{}, FieldError{"COMPOSE"}
			}
			if host == "${BIND_IP}" {
				host = r.Values["BIND_IP"]
			}
			key := baotaReference(published)
			if key != "" {
				publicParams[key] = true
				published = r.Values[key]
			}
			n, ok := baotaPortNumber(published)
			if !ok || slices.Contains(r.Ports, n) {
				if key == "" {
					key = "COMPOSE"
				}
				return Rendered{}, FieldError{key}
			}
			service.Ports[i] = host + ":" + published + ":" + target
			r.Ports = append(r.Ports, n)
		}
		rendered := baotaRenderedService{Image: service.Image, Ports: service.Ports, Labels: service.Labels}
		if len(service.Environment) != 0 {
			data, err := baotaContainerEnv(service.Environment, r.Values)
			if err != nil {
				return Rendered{}, err
			}
			r.Files[baotaContainerEnvFile] = data
			rendered.EnvFile = []string{baotaContainerEnvFile}
			// Values that are not already disclosed as published TCP ports stay
			// private regardless of how the upstream parameter is named.
			private := make(map[string]bool, len(r.Secrets))
			for _, key := range r.Secrets {
				private[key] = true
			}
			for _, key := range slices.Sorted(maps.Keys(service.Environment)) {
				param := baotaReference(service.Environment[key])
				if !publicParams[param] && !private[param] {
					private[param] = true
					r.Secrets = append(r.Secrets, param)
				}
			}
		}
		r.Baota = &BaotaReview{Image: rendered.Image, Bindings: rendered.Ports}
		final.Services[name] = rendered
	}
	r.Files[ComposeFile], err = yaml.Marshal(final)
	if err != nil {
		return Rendered{}, err
	}
	// Keep the project metadata used by directory backup and restore in .env.
	// Only the private service env_file carries the container environment.
	projectValues := maps.Clone(r.Values)
	for _, key := range r.Secrets {
		delete(projectValues, key)
	}
	r.Env, err = EncodeEnv(projectValues)
	return r, err
}

func baotaContainerEnv(environment, values map[string]string) ([]byte, error) {
	containerValues := make(map[string]string, len(environment))
	for name, reference := range environment {
		key := baotaReference(reference)
		value, ok := values[key]
		if !strings.HasPrefix(key, baotaParamPrefix) || !ok {
			return nil, FieldError{"COMPOSE"}
		}
		containerValues[name] = value
	}
	text, err := EncodeEnv(containerValues)
	return []byte(text), err
}

func baotaUnsupportedMetadata(app baota.App) error {
	// The inspection parser marks even independent, secret scalar env entries
	// as unsupported. Allow those only when this converter knows their type.
	secretScalar := make(map[string]bool)
	for _, variable := range app.Config.Env {
		if baotaParamKind(variable.Type, variable.Secret) == ParamPassword {
			secretScalar["env."+variable.Key+".type"] = true
		}
	}
	reasons := slices.Concat(app.Unsupported, app.Config.Unsupported)
	if len(app.Config.Depends) != 0 {
		reasons = append(reasons, "depend")
	}
	if len(app.Config.Volumes) != 0 {
		reasons = append(reasons, "volumes")
	}
	slices.Sort(reasons)
	var issues []error
	for _, reason := range slices.Compact(reasons) {
		if !secretScalar[reason] {
			issues = append(issues, errors.New(reason))
		}
	}
	return errors.Join(issues...)
}

func baotaComposeFields(data []byte) (string, map[string]ast.Node, error) {
	// Archive.ReadFile already enforced the byte, token and depth limits.
	tokens := lexer.Tokenize(string(data))
	var issues []error
	for _, item := range tokens {
		switch item.Type {
		case token.AnchorType, token.AliasType, token.TagType, token.DirectiveType:
			issues = append(issues, fmt.Errorf("line %d: YAML %s is unsupported", item.Position.Line, strings.ToLower(item.Type.String())))
		}
	}
	if len(issues) != 0 {
		return "", nil, errors.Join(ErrBaotaIncompatible, errors.Join(issues...))
	}
	file, err := parser.Parse(tokens, 0)
	if err != nil || len(file.Docs) != 1 {
		return "", nil, ErrBaotaTemplateInvalid
	}
	root, err := baotaMapping(file.Docs[0].Body, "Compose", "services", "version")
	if err != nil {
		return "", nil, err
	}
	if node := root["version"]; node != nil && !baotaComposeSchema.MatchString(baotaString(node)) {
		return "", nil, errors.Join(ErrBaotaIncompatible, baotaLine(node, "unsupported Compose version"))
	}
	services, ok := root["services"].(*ast.MappingNode)
	if !ok || len(services.Values) != 1 {
		return "", nil, errors.Join(ErrBaotaIncompatible, baotaLine(root["services"], "exactly one service is required"))
	}
	service := services.Values[0]
	name := baotaString(service.Key)
	if !monitor.ValidName(name) {
		return "", nil, errors.Join(ErrBaotaIncompatible, baotaLine(service.Key, "unsupported service name"))
	}
	fields, err := baotaMapping(service.Value, "service", "image", "ports", "environment")
	return name, fields, err
}

func baotaMapping(node ast.Node, scope string, allowed ...string) (map[string]ast.Node, error) {
	mapping, ok := node.(*ast.MappingNode)
	if !ok {
		return nil, errors.Join(ErrBaotaIncompatible, baotaLine(node, "%s must be a mapping", scope))
	}
	fields := make(map[string]ast.Node, len(mapping.Values))
	var issues []error
	for _, entry := range mapping.Values {
		key, ok := entry.Key.(*ast.StringNode)
		if !ok {
			issues = append(issues, baotaLine(entry.Key, "%s requires string keys", scope))
			continue
		}
		if _, exists := fields[key.Value]; exists {
			return nil, errors.Join(ErrBaotaTemplateInvalid, baotaLine(key, "duplicate YAML key %q", key.Value))
		}
		fields[key.Value] = entry.Value
		if len(allowed) != 0 && !slices.Contains(allowed, key.Value) {
			issues = append(issues, baotaLine(key, "%s field %q is unsupported", scope, key.Value))
		}
	}
	if len(issues) != 0 {
		return nil, errors.Join(ErrBaotaIncompatible, errors.Join(issues...))
	}
	return fields, nil
}

func baotaLine(node ast.Node, format string, args ...any) error {
	message := fmt.Sprintf(format, args...)
	if node == nil {
		return errors.New(message)
	}
	return fmt.Errorf("line %d: %s", node.GetToken().Position.Line, message)
}

func baotaString(node ast.Node) string {
	if text, ok := node.(*ast.StringNode); ok {
		return text.Value
	}
	return ""
}

func baotaReference(value string) string {
	key, ok := strings.CutPrefix(value, "${")
	if ok {
		if key, ok = strings.CutSuffix(key, "}"); ok && baotaVariable.MatchString(key) {
			return key
		}
	}
	return ""
}

func baotaImage(node ast.Node, groups []baota.VersionGroup) (string, []Version, error) {
	image := baotaString(node)
	colon := strings.LastIndexByte(image, ':')
	if colon <= strings.LastIndexByte(image, '/') || colon < 1 || colon > 255 || !baotaRepository.MatchString(image[:colon]) {
		return "", nil, baotaLine(node, "image requires a fixed repository and a tag")
	}
	repository, tag := image[:colon], image[colon+1:]
	if registry, _, _ := strings.Cut(repository, "/"); strings.Contains(registry, ":") {
		_, port, _ := strings.Cut(registry, ":")
		if _, ok := baotaPortNumber(port); !ok {
			return "", nil, baotaLine(node, "image registry port is invalid")
		}
	}
	if tagPattern.MatchString(tag) {
		return image, []Version{{Tag: tag, Default: true}}, nil
	}
	if key := baotaReference(tag); key != "VERSION" && key != "APP_VERSION" {
		return "", nil, baotaLine(node, "image tag must be literal, ${VERSION} or ${APP_VERSION}")
	}
	var versions []Version
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, tag := range group.Versions {
			if !tagPattern.MatchString(tag) || seen[tag] {
				return "", nil, baotaLine(node, "appversion contains an invalid or repeated image tag")
			}
			seen[tag] = true
			// Existing upgrade only edits .env; a literal image needs a new render.
			versions = append(versions, Version{Tag: tag, Default: len(versions) == 0, Upgrade: "manual"})
		}
	}
	if len(versions) == 0 {
		return "", nil, baotaLine(node, "image version variable requires appversion choices")
	}
	return repository + ":${VERSION}", versions, nil
}

type baotaForm struct {
	config baota.Config
	params map[string]Param
	keys   map[string]string
	order  []string
}

func baotaText(text string) Text { return Text{"en": text, "zh-Hans": text} }

func baotaParamKind(kind string, secret bool) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == ParamPassword || secret && slices.Contains([]string{"text", "string", "textarea"}, kind) {
		return ParamPassword
	}
	if secret {
		return ""
	}
	switch kind {
	case "text", "string", "textarea":
		return ParamString
	case "port":
		return ParamPort
	case "number":
		return ParamInt
	case "checkbox":
		return ParamBool
	case "url":
		return ParamURL
	}
	return ""
}

func (f *baotaForm) definition(ref string) (Param, error) {
	var kind, label string
	var fallback any
	var found bool
	for _, field := range f.config.Fields {
		if field.Name == ref {
			if found {
				return Param{}, fmt.Errorf("duplicate field definition for %s", ref)
			}
			kind, label, fallback, found = baotaParamKind(field.Type, field.Secret), field.Label, field.Default, true
		}
	}
	var envFound bool
	for _, variable := range f.config.Env {
		if variable.Key != ref {
			continue
		}
		envKind := baotaParamKind(variable.Type, variable.Secret)
		if envFound || found && kind != envKind && !(kind == ParamInt && envKind == ParamPort || kind == ParamPort && envKind == ParamInt) {
			return Param{}, fmt.Errorf("conflicting field/env definitions for %s", ref)
		}
		envFound = true
		if !found {
			kind, label, fallback = envKind, variable.Description, variable.Default
		} else if envKind == ParamPort {
			kind = ParamPort
			if fallback == nil {
				fallback = variable.Default
			}
		}
	}
	if kind == "" {
		return Param{}, fmt.Errorf("no supported field/env definition for %s", ref)
	}
	if label == "" {
		label = ref
	}
	param := Param{Key: baotaParamPrefix + strings.ToUpper(ref), Type: kind, Label: baotaText(label), Required: true}
	if kind == ParamPort && fallback != nil {
		if port, ok := baotaPortNumber(fmt.Sprint(fallback)); ok {
			param.Default = port
		}
	}
	return param, nil
}

func (f *baotaForm) add(ref string, envKey string) (string, error) {
	param, err := f.definition(ref)
	if err != nil {
		return "", err
	}
	previous := f.keys[param.Key]
	if previous != "" && previous != ref {
		return "", fmt.Errorf("parameter names %s and %s conflict", previous, ref)
	}
	if envKey == "" && param.Type != ParamPort {
		return "", fmt.Errorf("published port %s requires a port definition", ref)
	}
	if envKey != "" {
		param.Default = nil
		if used, ok := f.params[param.Key]; ok {
			param = used
		} else if param.Type == ParamPort {
			// A port inside the container environment is not a host publication.
			min, max := 1, 65535
			param.Type, param.Min, param.Max = ParamInt, &min, &max
		}
		if baotaSecretKey.MatchString(envKey) || baotaSecretKey.MatchString(ref) {
			if param.Type != ParamString && param.Type != ParamPassword {
				return "", fmt.Errorf("sensitive environment variable %s requires a text or secret definition", envKey)
			}
			param.Type = ParamPassword
		}
	}
	if previous == "" {
		f.order = append(f.order, param.Key)
	}
	f.keys[param.Key], f.params[param.Key] = ref, param
	return "${" + param.Key + "}", nil
}

func baotaPortNumber(value string) (int, bool) {
	if !baotaPortDigits.MatchString(value) {
		return 0, false
	}
	n, _ := strconv.Atoi(value)
	return n, n <= 65535
}

func baotaPortParts(value string) (host, published, target string, ok bool) {
	parts := strings.Split(strings.TrimSuffix(value, "/tcp"), ":")
	switch len(parts) {
	case 2:
		return "", parts[0], parts[1], true
	case 3:
		return parts[0], parts[1], parts[2], parts[0] != ""
	}
	return "", "", "", false
}

func (f *baotaForm) ports(node ast.Node) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	list, ok := node.(*ast.SequenceNode)
	if !ok {
		return nil, baotaLine(node, "ports must be a sequence of short TCP bindings")
	}
	var ports []string
	var issues []error
	seen := make(map[string]bool)
	for _, item := range list.Values {
		port, published, err := f.port(baotaString(item))
		if err == nil && seen[published] {
			err = errors.New("duplicate published port")
		}
		if err != nil {
			issues = append(issues, baotaLine(item, "ports: %v", err))
			continue
		}
		seen[published] = true
		ports = append(ports, port)
	}
	return ports, errors.Join(issues...)
}

func (f *baotaForm) port(value string) (bind, published string, err error) {
	host, published, target, ok := baotaPortParts(value)
	if _, valid := baotaPortNumber(target); !ok || !valid {
		return "", "", errors.New("expected published:target or host:published:target with a fixed TCP target")
	}
	hostRef := baotaReference(host)
	switch host {
	case "", "127.0.0.1":
	case "${HOST_IP}", "${BIND_IP}":
		if param, err := f.definition(hostRef); err != nil || param.Type != ParamString {
			return "", "", fmt.Errorf("%s requires a text field/env definition for the bind address", hostRef)
		}
	default:
		return "", "", errors.New("host must be loopback, omitted, or a supported bind variable")
	}
	bindIP := "127.0.0.1"
	if ref := baotaReference(published); ref != "" {
		if published, err = f.add(ref, ""); err != nil {
			return "", "", err
		}
		if hostRef != "" {
			bindIP = "${BIND_IP}"
		}
	} else if _, ok := baotaPortNumber(published); !ok {
		return "", "", errors.New("published port must be between 1 and 65535 or use a declared port parameter")
	}
	return bindIP + ":" + published + ":" + target, published, nil
}

func (f *baotaForm) environment(node ast.Node) (map[string]string, error) {
	if node == nil {
		return nil, nil
	}
	fields, err := baotaMapping(node, "environment")
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	environment := make(map[string]string, len(fields))
	var issues []error
	for _, key := range keys {
		value := fields[key]
		ref := baotaReference(baotaString(value))
		if !keyPattern.MatchString(key) || ref == "" {
			issues = append(issues, baotaLine(value, "environment requires a valid key and a single declared variable reference"))
			continue
		}
		mapped, err := f.add(ref, key)
		if err != nil {
			issues = append(issues, baotaLine(value, "environment %s: %v", key, err))
			continue
		}
		environment[key] = mapped
	}
	return environment, errors.Join(issues...)
}
