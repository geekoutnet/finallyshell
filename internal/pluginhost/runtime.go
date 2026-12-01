package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// Host is what the app gives a running plugin. Its methods are called on
// the goroutine of an Instance's call, never the UI thread, and may block.
type Host interface {
	// Run runs script with sh on the connection's server, as root when
	// root says, passing what it prints to output as it comes when output
	// is not nil. code is its exit status; err a failure to run it.
	Run(ctx context.Context, script string, root bool, output func(string)) (stdout, stderr string, code int, err error)
	// HTTPClient sends the plugin's requests.
	HTTPClient() *http.Client
	// SecretGet, SecretSet and SecretDelete read, keep and delete a secret
	// in the system's credential store.
	SecretGet(key string) (string, bool, error)
	SecretSet(key, value string) error
	SecretDelete(key string) error
	// HostID and HostTitle are the connection's host ("" for a global
	// plugin); Lang is the UI's language, as "zh-Hans".
	HostID() string
	HostTitle() string
	Lang() string
}

// ActionError is what an action threw: its message is for the user.
type ActionError struct{ Message string }

func (e *ActionError) Error() string { return e.Message }

// Instance is a plugin running for one host: its JavaScript runtime,
// which runs one call at a time.
type Instance struct {
	p    *Plugin
	host Host
	data *Data
	now  func() time.Time

	mu      sync.Mutex
	vm      *goja.Runtime
	exports *goja.Object
	// ctx and output are the running call's.
	ctx    context.Context
	output func(string)

	life   context.Context
	cancel context.CancelFunc
}

// Start runs p's main.js for host, with its settings in data.
func Start(p *Plugin, host Host, data *Data) (*Instance, error) {
	in := &Instance{p: p, host: host, data: data, now: time.Now, vm: goja.New()}
	in.life, in.cancel = context.WithCancel(context.Background())
	in.vm.SetFieldNameMapper(goja.UncapFieldNameMapper())
	module := in.vm.NewObject()
	exports := in.vm.NewObject()
	_ = module.Set("exports", exports)
	_ = in.vm.Set("module", module)
	_ = in.vm.Set("exports", exports)
	in.install()
	in.ctx = in.life
	stop := time.AfterFunc(10*time.Second, func() { in.vm.Interrupt("main.js took too long") })
	_, err := in.vm.RunScript("main.js", p.Script)
	stop.Stop()
	if err != nil {
		in.cancel()
		return nil, fmt.Errorf("plugin %s: %w", p.ID, scriptError(err))
	}
	in.exports = module.Get("exports").ToObject(in.vm)
	return in, nil
}

// Plugin is the plugin it runs.
func (in *Instance) Plugin() *Plugin { return in.p }

// Close stops its call, if any, and every later one.
func (in *Instance) Close() {
	in.cancel()
	in.vm.Interrupt(context.Canceled)
}

// Has says whether main.js exports the action.
func (in *Instance) Has(action string) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	_, ok := goja.AssertFunction(in.exports.Get(action))
	return ok
}

// ErrNoAction is the error of calling an action main.js does not export.
var ErrNoAction = errors.New("no such action")

// Call runs the action, main.js's export of that name, with args, and
// returns what it returned, as Go values (maps, slices, strings, int64,
// float64, bool, nil). What it logs and what ssh.run({log: true}) prints
// goes to output. It waits for the calls before it.
func (in *Instance) Call(ctx context.Context, action string, args map[string]any, output func(string)) (any, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.life.Err(); err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(in.exports.Get(action))
	if !ok {
		return nil, fmt.Errorf("plugin %s: %w %q", in.p.ID, ErrNoAction, action)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopLife := context.AfterFunc(in.life, cancel)
	defer stopLife()
	stop := context.AfterFunc(ctx, func() { in.vm.Interrupt(ctx.Err()) })
	defer func() {
		stop()
		in.vm.ClearInterrupt()
		in.ctx, in.output = in.life, nil
	}()
	in.ctx, in.output = ctx, output
	if args == nil {
		args = map[string]any{}
	}
	v, err := fn(goja.Undefined(), in.vm.ToValue(args))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, scriptError(err)
	}
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	return v.Export(), nil
}

// scriptError turns what a script threw into an error: an ActionError for
// an Error or a string it threw.
func scriptError(err error) error {
	var exc *goja.Exception
	if errors.As(err, &exc) {
		if obj, ok := exc.Value().(*goja.Object); ok {
			if msg := obj.Get("message"); msg != nil && !goja.IsUndefined(msg) {
				return &ActionError{Message: msg.String()}
			}
		}
		return &ActionError{Message: exc.Value().String()}
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		if e, ok := interrupted.Value().(error); ok {
			return e
		}
		return fmt.Errorf("%v", interrupted.Value())
	}
	return err
}

func (in *Instance) throw(format string, args ...any) {
	panic(in.vm.NewGoError(fmt.Errorf(format, args...)))
}

// install defines the API main.js sees.
func (in *Instance) install() {
	vm := in.vm
	set := func(obj *goja.Object, name string, v any) { _ = obj.Set(name, v) }
	logFn := func(call goja.FunctionCall) goja.Value {
		parts := make([]string, len(call.Arguments))
		for i, a := range call.Arguments {
			parts[i] = a.String()
		}
		if in.output != nil {
			in.output(strings.Join(parts, " ") + "\n")
		}
		return goja.Undefined()
	}
	_ = vm.Set("log", logFn)
	console := vm.NewObject()
	set(console, "log", logFn)
	_ = vm.Set("console", console)

	app := vm.NewObject()
	set(app, "lang", in.host.Lang())
	_ = vm.Set("app", app)

	plugin := vm.NewObject()
	set(plugin, "id", in.p.ID)
	set(plugin, "version", in.p.Version)
	set(plugin, "file", func(name string) string {
		data, err := in.p.File(name)
		if err != nil {
			in.throw("%v", err)
		}
		return string(data)
	})
	_ = vm.Set("plugin", plugin)

	host := vm.NewObject()
	set(host, "id", in.host.HostID())
	set(host, "title", in.host.HostTitle())
	_ = vm.Set("host", host)

	sh := vm.NewObject()
	set(sh, "quote", func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" })
	_ = vm.Set("sh", sh)

	ssh := vm.NewObject()
	set(ssh, "run", in.sshRun)
	_ = vm.Set("ssh", ssh)

	httpObj := vm.NewObject()
	set(httpObj, "fetch", in.fetch)
	_ = vm.Set("http", httpObj)

	crypto := vm.NewObject()
	set(crypto, "hmac", func(alg, key, data, enc string) string {
		h := in.hasher(alg)
		mac := hmac.New(h, []byte(key))
		mac.Write([]byte(data))
		return encode(mac.Sum(nil), enc, "base64")
	})
	set(crypto, "hash", func(alg, data, enc string) string {
		h := in.hasher(alg)()
		h.Write([]byte(data))
		return encode(h.Sum(nil), enc, "hex")
	})
	_ = vm.Set("crypto", crypto)

	b64 := vm.NewObject()
	set(b64, "encode", func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) })
	set(b64, "decode", func(s string) string {
		data, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			in.throw("base64: %v", err)
		}
		return string(data)
	})
	_ = vm.Set("base64", b64)

	xmlObj := vm.NewObject()
	set(xmlObj, "parse", func(text string) any {
		v, err := parseXML(text)
		if err != nil {
			in.throw("xml: %v", err)
		}
		return v
	})
	_ = vm.Set("xml", xmlObj)

	clock := vm.NewObject()
	set(clock, "httpDate", func() string { return in.now().UTC().Format(http.TimeFormat) })
	set(clock, "iso", func() string { return in.now().UTC().Format(time.RFC3339) })
	_ = vm.Set("clock", clock)

	settings := vm.NewObject()
	set(settings, "get", func(key string) goja.Value {
		v, ok, err := in.setting(key)
		if err != nil {
			in.throw("%v", err)
		}
		if !ok {
			return goja.Null()
		}
		return vm.ToValue(v)
	})
	set(settings, "set", func(key, value string) {
		if err := in.setSetting(key, value); err != nil {
			in.throw("%v", err)
		}
	})
	_ = vm.Set("settings", settings)
}

func (in *Instance) hasher(alg string) func() hash.Hash {
	switch strings.ToLower(alg) {
	case "sha1":
		return sha1.New
	case "sha256":
		return sha256.New
	case "md5":
		return md5.New
	}
	in.throw("crypto: unknown algorithm %q", alg)
	return nil
}

func encode(data []byte, enc, def string) string {
	if enc == "" {
		enc = def
	}
	if enc == "hex" {
		return hex.EncodeToString(data)
	}
	return base64.StdEncoding.EncodeToString(data)
}

func (in *Instance) options(v goja.Value) map[string]any {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return map[string]any{}
	}
	m, _ := v.Export().(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func (in *Instance) sshRun(call goja.FunctionCall) goja.Value {
	script := call.Argument(0).String()
	opts := in.options(call.Argument(1))
	root := Truthy(opts["root"])
	if !in.p.Permissions.Can("exec") || root && !in.p.Permissions.Can("root") {
		panic(in.vm.NewTypeError("plugin %s has no permission to run commands%s on the server", in.p.ID, map[bool]string{true: " as root"}[root]))
	}
	var output func(string)
	if Truthy(opts["log"]) {
		output = in.output
	}
	stdout, stderr, code, err := in.host.Run(in.ctx, script, root, output)
	if in.ctx.Err() != nil {
		panic(in.vm.NewGoError(in.ctx.Err()))
	}
	result := map[string]any{"ok": err == nil && code == 0, "code": int64(code), "stdout": stdout, "stderr": stderr, "error": ""}
	if err != nil {
		result["error"] = err.Error()
	}
	return in.vm.ToValue(result)
}

const maxResponse = 16 << 20

func (in *Instance) fetch(call goja.FunctionCall) goja.Value {
	target := call.Argument(0).String()
	opts := in.options(call.Argument(1))
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		panic(in.vm.NewTypeError("http.fetch: bad URL %q", target))
	}
	if !in.p.Permissions.AllowsHost(u.Hostname()) {
		panic(in.vm.NewTypeError("plugin %s has no permission to reach %s", in.p.ID, u.Hostname()))
	}
	method, _ := opts["method"].(string)
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if b, ok := opts["body"].(string); ok {
		body = strings.NewReader(b)
	}
	req, err := http.NewRequestWithContext(in.ctx, strings.ToUpper(method), target, body)
	if err != nil {
		in.throw("http.fetch: %v", err)
	}
	if headers, ok := opts["headers"].(map[string]any); ok {
		for k, v := range headers {
			req.Header.Set(k, Str(v))
		}
	}
	base := in.host.HTTPClient()
	client := *base
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if !in.p.Permissions.AllowsHost(r.URL.Hostname()) {
			return fmt.Errorf("plugin %s has no permission to reach %s", in.p.ID, r.URL.Hostname())
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		in.throw("%v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		in.throw("%v", err)
	}
	if len(data) > maxResponse {
		in.throw("http.fetch: the response is larger than %d bytes", maxResponse)
	}
	headers := map[string]any{}
	for k, v := range resp.Header {
		headers[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	return in.vm.ToValue(map[string]any{
		"status": int64(resp.StatusCode), "ok": resp.StatusCode/100 == 2, "body": string(data), "headers": headers,
	})
}

// settingHost is the host a setting's value belongs to: "" for a global
// one.
func (in *Instance) settingHost(s Setting) string {
	if in.p.SettingScope(s) == ScopeHost {
		return in.host.HostID()
	}
	return ""
}

func (in *Instance) setting(key string) (string, bool, error) {
	s := in.p.Setting(key)
	if s == nil {
		return "", false, fmt.Errorf("plugin %s declares no setting %q", in.p.ID, key)
	}
	host := in.settingHost(*s)
	if s.Secret() {
		return in.host.SecretGet(in.data.SecretKey(host, key))
	}
	if v, ok := in.data.Get(host, key); ok {
		return v, true, nil
	}
	return s.Default, s.Default != "", nil
}

func (in *Instance) setSetting(key, value string) error {
	s := in.p.Setting(key)
	if s == nil {
		return fmt.Errorf("plugin %s declares no setting %q", in.p.ID, key)
	}
	host := in.settingHost(*s)
	if s.Secret() {
		secretKey := in.data.SecretKey(host, key)
		if err := in.host.SecretSet(secretKey, value); err != nil {
			return err
		}
		return in.data.NoteSecret(secretKey)
	}
	return in.data.Set(host, key, value)
}

// SettingsState is what the settings form shows: the values of the
// settings but passwords, and which passwords are kept.
type SettingsState struct {
	Values map[string]string
	Saved  map[string]bool
}

// Settings reads the settings for the form. It waits for the calls before
// it.
func (in *Instance) Settings() (SettingsState, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	st := SettingsState{Values: map[string]string{}, Saved: map[string]bool{}}
	for _, s := range in.p.Settings {
		v, ok, err := in.setting(s.Key)
		if err != nil {
			return st, err
		}
		if s.Secret() {
			st.Saved[s.Key] = ok && v != ""
		} else {
			st.Values[s.Key] = v
		}
	}
	return st, nil
}

// ErrRequired is wrapped by the error of a required setting left empty.
var ErrRequired = errors.New("required")

// ClearSettings deletes the settings the settings form shows for this
// host: a server plugin's per-host ones (its global ones serve every
// server), every one of a global plugin. Its passwords leave the
// credential store, and the sync deletes them on the other devices too.
// It waits for the calls before it.
func (in *Instance) ClearSettings() error {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, s := range in.p.Settings {
		if in.p.Scope == ScopeServer && in.p.SettingScope(s) != ScopeHost {
			continue
		}
		host := in.settingHost(s)
		if s.Secret() {
			key := in.data.SecretKey(host, s.Key)
			if err := in.host.SecretDelete(key); err != nil {
				return err
			}
			if err := in.data.ForgetSecret(key); err != nil {
				return err
			}
		} else if err := in.data.Delete(host, s.Key); err != nil {
			return err
		}
	}
	return nil
}

// SaveSettings keeps the settings' values from the form: an empty
// password keeps the one saved. Before, the settings form's Validate
// action gets them all, and may throw to refuse them.
func (in *Instance) SaveSettings(ctx context.Context, values map[string]string) error {
	merged := map[string]any{}
	in.mu.Lock()
	for _, s := range in.p.Settings {
		v := strings.TrimSpace(values[s.Key])
		if s.Secret() && v == "" {
			old, ok, err := in.setting(s.Key)
			if err != nil {
				in.mu.Unlock()
				return err
			}
			if ok {
				v = old
			}
		}
		if s.Required && v == "" {
			in.mu.Unlock()
			return fmt.Errorf("%s: %w", s.Label.In(in.host.Lang()), ErrRequired)
		}
		merged[s.Key] = v
	}
	in.mu.Unlock()
	if f := in.p.UI.SettingsForm; f != nil && f.Validate != "" {
		if _, err := in.Call(ctx, f.Validate, merged, nil); err != nil {
			return err
		}
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, s := range in.p.Settings {
		if err := in.setSetting(s.Key, merged[s.Key].(string)); err != nil {
			return err
		}
	}
	return nil
}

// parseXML reads XML into plain values: an element with child elements is
// an object of them (an array for a name repeated), one without is its
// text. The root is an object of its name.
func parseXML(text string) (any, error) {
	d := xml.NewDecoder(strings.NewReader(text))
	type frame struct {
		name     string
		children map[string]any
		order    []string
		text     strings.Builder
	}
	var stack []*frame
	var root map[string]any
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, &frame{name: t.Name.Local})
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.EndElement:
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			var value any = f.text.String()
			if f.children != nil {
				value = f.children
			}
			if len(stack) == 0 {
				root = map[string]any{f.name: value}
				continue
			}
			parent := stack[len(stack)-1]
			if parent.children == nil {
				parent.children = map[string]any{}
			}
			switch prev := parent.children[f.name].(type) {
			case nil:
				parent.children[f.name] = value
			case []any:
				parent.children[f.name] = append(prev, value)
			default:
				parent.children[f.name] = []any{prev, value}
			}
		}
	}
	if root == nil {
		return nil, errors.New("no element")
	}
	return root, nil
}

// Str is a value of a row or an option as text.
func Str(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprint(int64(v))
		}
	}
	return fmt.Sprint(v)
}
