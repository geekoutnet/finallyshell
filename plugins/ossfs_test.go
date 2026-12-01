package plugins

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/pluginhost"

	"golang.org/x/crypto/ssh"
)

func TestEveryPluginLoads(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p, err := pluginhost.Load(e.Name())
		if err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		filepath.WalkDir(e.Name(), func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if data, _ := os.ReadFile(path); strings.Contains(string(data), "\r") {
					t.Errorf("%s has CR line endings: servers' sh cannot run them", path)
				}
			}
			return nil
		})
		if p.ID != e.Name() {
			t.Errorf("folder %s holds plugin %s", e.Name(), p.ID)
		}
		for _, lang := range []string{"en", "zh-Hans"} {
			if p.Name.In(lang) == "" || p.Description.In(lang) == "" {
				t.Errorf("%s: no name or description in %s", p.ID, lang)
			}
		}
		n++
	}
	if n == 0 {
		t.Fatal("no plugins")
	}
}

// shHost runs the plugin's scripts with the real sh, in a sandbox: the
// files of BaoTa's plugin are under dir, and stubs stand for ossfs,
// fusermount, ps and chkconfig.
type shHost struct {
	t      *testing.T
	dir    string
	env    []string
	client *http.Client

	mu      sync.Mutex
	secrets map[string]string
	roots   []bool
}

func newSHHost(t *testing.T, withOSSFS bool) *shHost {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	slash := filepath.ToSlash
	stubs := map[string]string{
		"fusermount": `grep -v " $2 fuse.ossfs " "$OSSFS_MOUNTS" > "$OSSFS_MOUNTS.tmp"; mv "$OSSFS_MOUNTS.tmp" "$OSSFS_MOUNTS"`,
		"ps":         `exit 0`,
		"chkconfig":  `echo "$*" >> "$OSSFS_LOG"`,
	}
	if withOSSFS {
		stubs["ossfs"] = `if [ "$1" = --version ]; then echo 'Aliyun Open Storage Service File System V1.91.12'; exit 0; fi
if [ "$1" = failing ]; then echo 'ossfs: Failed to check bucket : Bucket not found' >&2; exit 1; fi
echo "$*" >> "$OSSFS_LOG"
echo "ossfs $2 fuse.ossfs rw,nosuid,nodev 0 0" >> "$OSSFS_MOUNTS"`
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "mounts"), []byte("proc /proc proc rw 0 0\n"), 0o644)
	h := &shHost{t: t, dir: dir, secrets: map[string]string{}}
	h.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"OSSFS_MOUNTS="+slash(filepath.Join(dir, "mounts")),
		"OSSFS_PASSWD="+slash(filepath.Join(dir, "passwd")),
		"OSSFS_INIT="+slash(filepath.Join(dir, "init")),
		"OSSFS_ROOT="+slash(filepath.Join(dir, "root")),
		"OSSFS_LOG="+slash(filepath.Join(dir, "log")),
	)
	return h
}

func (h *shHost) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	h.mu.Lock()
	h.roots = append(h.roots, root)
	h.mu.Unlock()
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = h.env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if output != nil {
		output(stdout.String())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), 0, err
}

func (h *shHost) HTTPClient() *http.Client { return h.client }
func (h *shHost) SecretGet(key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.secrets[key]
	return v, ok, nil
}
func (h *shHost) SecretSet(key, value string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.secrets[key] = value
	return nil
}
func (h *shHost) SecretDelete(key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.secrets, key)
	return nil
}
func (h *shHost) HostID() string    { return "h1" }
func (h *shHost) HostTitle() string { return "web-1" }
func (h *shHost) Lang() string      { return "zh-Hans" }

func (h *shHost) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(h.dir, name))
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// fakeOSS is the OSS API for the keys LTAItest / s3cret: it checks each
// request's signature, lists its buckets and creates new ones.
type fakeOSS struct {
	mu      sync.Mutex
	buckets map[string]string // name → region
	created []string
	// objects are how many files each bucket holds; deleted the buckets
	// deleted.
	objects map[string]int
	deleted []string
}

func (o *fakeOSS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	host := r.Header.Get("X-Original-Host")
	resource := "/"
	if bucket, region, ok := strings.Cut(strings.TrimSuffix(host, ".aliyuncs.com"), "."); ok {
		resource = "/" + bucket + "/"
		_ = region
	}
	toSign := r.Method + "\n\n" + r.Header.Get("Content-Type") + "\n" + r.Header.Get("Date") + "\n" + resource
	mac := hmac.New(sha1.New, []byte("s3cret"))
	mac.Write([]byte(toSign))
	if r.Header.Get("Authorization") != "OSS LTAItest:"+base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>bad</Message></Error>`)
		return
	}
	if bucket, _, ok := strings.Cut(strings.TrimSuffix(host, ".aliyuncs.com"), "."); ok && r.Method != http.MethodPut {
		if _, exists := o.buckets[bucket]; !exists {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>no</Message></Error>`)
			return
		}
		switch r.Method {
		case http.MethodDelete:
			if o.objects[bucket] > 0 {
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, `<Error><Code>BucketNotEmpty</Code><Message>not empty</Message></Error>`)
				return
			}
			delete(o.buckets, bucket)
			o.deleted = append(o.deleted, bucket)
			w.WriteHeader(http.StatusNoContent)
		default:
			io.WriteString(w, `<ListBucketResult><Name>`+bucket+`</Name>`)
			if o.objects[bucket] > 0 {
				io.WriteString(w, `<Contents><Key>a.txt</Key></Contents>`)
			}
			io.WriteString(w, `</ListBucketResult>`)
		}
		return
	}
	if r.Method == http.MethodPut {
		bucket, region, _ := strings.Cut(strings.TrimSuffix(host, ".aliyuncs.com"), ".")
		if _, taken := o.buckets[bucket]; taken {
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `<Error><Code>BucketAlreadyExists</Code><Message>taken</Message></Error>`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "<StorageClass>Standard</StorageClass>") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		o.buckets[bucket] = region
		o.created = append(o.created, bucket+"@"+region)
		return
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult><Buckets>`)
	for name, region := range o.buckets {
		fmt.Fprintf(&b, `<Bucket><Name>%s</Name><Location>%s</Location></Bucket>`, name, region)
	}
	b.WriteString(`</Buckets></ListAllMyBucketsResult>`)
	io.WriteString(w, b.String())
}

// toServer sends every request to the test server, keeping its host in a
// header.
type toServer struct{ target *url.URL }

func (s toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-Original-Host", req.URL.Host)
	req.URL.Scheme, req.URL.Host = s.target.Scheme, s.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func startOSSFS(t *testing.T, h *shHost, oss *fakeOSS) *pluginhost.Instance {
	t.Helper()
	server := httptest.NewServer(oss)
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	h.client = &http.Client{Transport: toServer{target}}
	p, err := pluginhost.Load("ossfs")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := pluginhost.OpenStore(t.TempDir())
	in, err := pluginhost.Start(p, h, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(in.Close)
	return in
}

func call(t *testing.T, in *pluginhost.Instance, action string, args map[string]any) map[string]any {
	t.Helper()
	got, err := in.Call(context.Background(), action, args, nil)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	m, _ := got.(map[string]any)
	return m
}

func rowsOf(t *testing.T, list map[string]any) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, r := range list["rows"].([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

func TestOSSFSMountsAndUnmountsLikeBaoTa(t *testing.T) {
	h := newSHHost(t, true)
	oss := &fakeOSS{buckets: map[string]string{"lanyu-resource": "oss-cn-shanghai"}}
	in := startOSSFS(t, h, oss)

	// No keys: an empty list that asks for them.
	list := call(t, in, "list", nil)
	if len(list["rows"].([]any)) != 0 || list["banner"].(map[string]any)["kind"] != "info" {
		t.Fatalf("without keys: %#v", list)
	}
	// Keys the API refuses are not kept.
	err := in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "wrong"})
	if err == nil || !strings.Contains(err.Error(), "AccessKey Secret 不正确") {
		t.Fatalf("bad keys: %v", err)
	}
	if err := in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if h.secrets["plugin/ossfs/host/h1/accessKeySecret"] != "s3cret" {
		t.Fatalf("secrets = %v", h.secrets)
	}

	list = call(t, in, "list", nil)
	rows := rowsOf(t, list)
	if len(rows) != 1 || rows[0]["bucket"] != "lanyu-resource" || rows[0]["regionTitle"] != "华东2（上海）" || rows[0]["mounted"] != false ||
		rows[0]["defaultPath"] != "/www/ossfs/alioss/lanyu-resource" || list["banner"] != nil {
		t.Fatalf("list = %#v", list)
	}
	form := call(t, in, "mountForm", rows[0])["values"].(map[string]any)
	if form["path"] != "/www/ossfs/alioss/lanyu-resource" || form["intranet"] != false {
		t.Fatalf("mountForm = %#v", form)
	}

	// Mount, as the form submits it: the row's fields and the form's.
	args := map[string]any{}
	for k, v := range rows[0] {
		args[k] = v
	}
	args["path"], args["intranet"] = "/www/ossfs/alioss/lanyu-resource", true
	var logged strings.Builder
	if _, err := in.Call(context.Background(), "mount", args, func(s string) { logged.WriteString(s) }); err != nil {
		t.Fatalf("mount: %v\n%s", err, logged.String())
	}
	passwdPath := filepath.ToSlash(filepath.Join(h.dir, "passwd"))
	line := "ossfs lanyu-resource /www/ossfs/alioss/lanyu-resource -o passwd_file=" + passwdPath + " -o url=https://oss-cn-shanghai-internal.aliyuncs.com"
	if got := h.read("passwd"); got != "lanyu-resource:LTAItest:s3cret\n" {
		t.Fatalf("passwd = %q", got)
	}
	init := h.read("init")
	if !strings.HasPrefix(init, "#!/bin/bash\n# chkconfig: 2345 90 10") || !strings.HasSuffix(init, "#MOUNT#\n"+line+"\n") {
		t.Fatalf("init = %q", init)
	}
	if log := h.read("log"); !strings.Contains(log, "--add ossfs") || !strings.Contains(log, "lanyu-resource /www/ossfs/alioss/lanyu-resource -o passwd_file=") {
		t.Fatalf("log = %q", log)
	}
	if strings.Contains(logged.String(), "s3cret") || !strings.Contains(logged.String(), "mounted /www/ossfs/alioss/lanyu-resource") {
		t.Fatalf("mount output = %q", logged.String())
	}
	for _, root := range h.roots[len(h.roots)-1:] {
		if !root {
			t.Fatal("mount did not run as root")
		}
	}

	rows = rowsOf(t, call(t, in, "list", nil))
	if len(rows) != 1 || rows[0]["mounted"] != true || rows[0]["path"] != "/www/ossfs/alioss/lanyu-resource" || rows[0]["intranet"] != true {
		t.Fatalf("after mount: %#v", rows)
	}
	// Mounting it again on the same folder is refused.
	if _, err := in.Call(context.Background(), "mount", args, nil); err == nil || !strings.Contains(err.Error(), "already a mount point") {
		t.Fatalf("second mount: %v", err)
	}

	if _, err := in.Call(context.Background(), "unmount", rows[0], nil); err != nil {
		t.Fatal(err)
	}
	if got := h.read("passwd"); got != "" {
		t.Fatalf("passwd after unmount = %q", got)
	}
	if init := h.read("init"); strings.Contains(init, "ossfs lanyu-resource") || !strings.HasSuffix(init, "#MOUNT#\n") {
		t.Fatalf("init after unmount = %q", init)
	}
	rows = rowsOf(t, call(t, in, "list", nil))
	if rows[0]["mounted"] != false {
		t.Fatalf("after unmount: %#v", rows)
	}
}

func TestOSSFSKeepsOtherBucketsAndBaoTaMounts(t *testing.T) {
	h := newSHHost(t, true)
	in := startOSSFS(t, h, &fakeOSS{buckets: map[string]string{}})
	// A mount BaoTa made, of a bucket of another account, is listed.
	os.WriteFile(filepath.Join(h.dir, "passwd"), []byte("other:ID:SECRET\n"), 0o600)
	os.WriteFile(filepath.Join(h.dir, "init"), []byte("#!/bin/bash\n#MOUNT#\nossfs other /data/other -o passwd_file=/etc/passwd-alioss_ossfs -o url=https://oss-cn-beijing.aliyuncs.com\n"), 0o755)
	f, _ := os.OpenFile(filepath.Join(h.dir, "mounts"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("ossfs /data/other fuse.ossfs rw 0 0\n")
	f.Close()
	in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"})
	rows := rowsOf(t, call(t, in, "list", nil))
	if len(rows) != 1 || rows[0]["bucket"] != "other" || rows[0]["regionTitle"] != "华北2（北京）" || rows[0]["mounted"] != true {
		t.Fatalf("rows = %#v", rows)
	}
	// Mounting a new bucket keeps the other's keys and line.
	if _, err := in.Call(context.Background(), "mount", map[string]any{"bucket": "mine", "region": "oss-cn-hangzhou", "path": "/data/mine"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.read("passwd"); got != "other:ID:SECRET\nmine:LTAItest:s3cret\n" {
		t.Fatalf("passwd = %q", got)
	}
	if init := h.read("init"); !strings.Contains(init, "ossfs other /data/other") || !strings.Contains(init, "ossfs mine /data/mine") {
		t.Fatalf("init = %q", init)
	}
	if _, err := in.Call(context.Background(), "unmount", map[string]any{"bucket": "other", "path": "/data/other"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.read("passwd"); got != "mine:LTAItest:s3cret\n" {
		t.Fatalf("passwd after unmounting other = %q", got)
	}
}

func TestOSSFSRefusesBadInput(t *testing.T) {
	h := newSHHost(t, true)
	in := startOSSFS(t, h, &fakeOSS{buckets: map[string]string{}})
	in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"})
	for _, args := range []map[string]any{
		{"bucket": "Bad_Name", "region": "oss-cn-hangzhou", "path": "/data/x"},
		{"bucket": "good", "region": "oss-cn-hangzhou", "path": "/etc"},
		{"bucket": "good", "region": "oss-cn-hangzhou", "path": "/data/x;reboot"},
		{"bucket": "good", "region": "oss-cn-hangzhou", "path": "/data/../etc"},
		{"bucket": "good", "region": "", "path": "/data/x"},
	} {
		if _, err := in.Call(context.Background(), "mount", args, nil); err == nil {
			t.Errorf("mount %v ran", args)
		}
	}
	if _, err := os.Stat(filepath.Join(h.dir, "passwd")); err == nil {
		t.Fatal("a refused mount wrote the passwd file")
	}
	// A mount ossfs refuses leaves no keys behind, and keeps keys that were
	// there before.
	os.WriteFile(filepath.Join(h.dir, "passwd"), []byte("other:ID:SECRET\n"), 0o600)
	if _, err := in.Call(context.Background(), "mount", map[string]any{"bucket": "failing", "region": "oss-cn-hangzhou", "path": "/data/failing"}, nil); err == nil || !strings.Contains(err.Error(), "Bucket not found") {
		t.Fatalf("failing mount: %v", err)
	}
	if got := h.read("passwd"); got != "other:ID:SECRET\n" {
		t.Fatalf("passwd after a failed mount = %q", got)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "init")); err == nil {
		t.Fatal("a failed mount was added to the init script")
	}
	os.Remove(filepath.Join(h.dir, "passwd"))
	// A non-empty folder is refused by the script.
	os.MkdirAll(filepath.Join(h.dir, "root", "data", "full"), 0o755)
	os.WriteFile(filepath.Join(h.dir, "root", "data", "full", "f"), nil, 0o644)
	if _, err := in.Call(context.Background(), "mount", map[string]any{"bucket": "good", "region": "oss-cn-hangzhou", "path": "/data/full"}, nil); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("non-empty folder: %v", err)
	}
}

func TestOSSFSCreatesBuckets(t *testing.T) {
	h := newSHHost(t, true)
	oss := &fakeOSS{buckets: map[string]string{"taken": "oss-cn-hangzhou"}}
	in := startOSSFS(t, h, oss)
	if _, err := in.Call(context.Background(), "createBucket", map[string]any{"bucket": "new-one", "region": "oss-cn-beijing"}, nil); err == nil {
		t.Fatal("created without keys")
	}
	in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"})
	if got := call(t, in, "createBucket", map[string]any{"bucket": "new-one", "region": "oss-cn-beijing"}); !strings.Contains(got["msg"].(string), "new-one") {
		t.Fatal(got)
	}
	if len(oss.created) != 1 || oss.created[0] != "new-one@oss-cn-beijing" {
		t.Fatalf("created = %v", oss.created)
	}
	if _, err := in.Call(context.Background(), "createBucket", map[string]any{"bucket": "taken", "region": "oss-cn-hangzhou"}, nil); err == nil || !strings.Contains(err.Error(), "已被占用") {
		t.Fatalf("taken: %v", err)
	}
	regions, _ := in.Call(context.Background(), "regions", nil, nil)
	if r := regions.([]any); len(r) != 27 || r[0].(map[string]any)["value"] != "oss-ap-south-1" || r[0].(map[string]any)["label"] != "印度（孟买）" {
		t.Fatalf("regions = %v", regions)
	}
}

func TestOSSFSOffersTheInstall(t *testing.T) {
	h := newSHHost(t, false)
	in := startOSSFS(t, h, &fakeOSS{buckets: map[string]string{}})
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/etc/os-release"); err == nil {
			banner := call(t, in, "list", nil)["banner"].(map[string]any)
			if banner["kind"] != "warning" || !strings.Contains(banner["text"].(string), "ossfs") {
				t.Fatalf("banner = %v", banner)
			}
		}
	}
	for os, want := range map[string]string{
		"centos 7 x86_64":        "ossfs_1.91.12_centos7.0_x86_64.rpm",
		"centos 8 x86_64":        "ossfs_1.91.12_centos8.0_x86_64.rpm",
		"rocky 9.4 x86_64":       "ossfs_1.91.12_rockylinux9_x86_64.rpm",
		"almalinux 10.0 x86_64":  "ossfs_1.91.12_rockylinux9_x86_64.rpm",
		"opencloudos 8.8 x86_64": "ossfs_1.91.12_centos8.0_x86_64.rpm",
		"alinux 3 aarch64":       "ossfs_1.91.12_alinux3_aarch64.rpm",
		"alinux 2 x86_64":        "ossfs_1.91.12_alinux2_x86_64.rpm",
		"ubuntu 20.04 x86_64":    "ossfs_1.91.12_ubuntu20.04_amd64.deb",
		"ubuntu 22.04 x86_64":    "ossfs_1.91.12_ubuntu22.04_amd64.deb",
		"ubuntu 24.10 x86_64":    "ossfs_1.91.12_ubuntu24.04_amd64.deb",
		"debian 11 x86_64":       "ossfs_1.91.12_ubuntu20.04_amd64.deb",
		"debian 12 x86_64":       "ossfs_1.91.12_ubuntu22.04_amd64.deb",
		"debian 13 x86_64":       "ossfs_1.91.12_ubuntu24.04_amd64.deb",
		"ubuntu 22.04 aarch64":   "",
		"centos 7 aarch64":       "",
		"alpine 3.20 x86_64":     "",
		"centos 6 x86_64":        "",
	} {
		f := strings.Fields(os)
		got, err := in.Call(context.Background(), "_packageFor", map[string]any{"id": f[0], "versionID": f[1], "arch": f[2]}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if got != nil {
				t.Errorf("%s: %v", os, got)
			}
			continue
		}
		m, _ := got.(map[string]any)
		if m == nil || m["url"] != "https://gosspublic.alicdn.com/ossfs/"+want || m["deb"] != strings.HasSuffix(want, ".deb") {
			t.Errorf("%s: %v", os, got)
		}
	}
}

// TestOSSFSLiveListsBuckets lists a real account's buckets through the
// plugin, read only: OSSFS_LIVE_ID and OSSFS_LIVE_SECRET give its keys.
func TestOSSFSLiveListsBuckets(t *testing.T) {
	id, secret := os.Getenv("OSSFS_LIVE_ID"), os.Getenv("OSSFS_LIVE_SECRET")
	if id == "" || secret == "" {
		t.Skip("set OSSFS_LIVE_ID and OSSFS_LIVE_SECRET to list a real account's buckets")
	}
	h := newSHHost(t, true)
	p, err := pluginhost.Load("ossfs")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := pluginhost.OpenStore(t.TempDir())
	h.client = http.DefaultClient
	in, err := pluginhost.Start(p, h, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := in.SaveSettings(context.Background(), map[string]string{"accessKeyId": id, "accessKeySecret": secret + "x"}); err == nil {
		t.Fatal("a wrong secret was accepted")
	} else {
		t.Logf("wrong secret: %v", err)
	}
	if err := in.SaveSettings(context.Background(), map[string]string{"accessKeyId": id, "accessKeySecret": secret}); err != nil {
		t.Fatal(err)
	}
	for _, row := range rowsOf(t, call(t, in, "list", nil)) {
		t.Logf("%v %v %v", row["bucket"], row["region"], row["mounted"])
	}
}

// A server BaoTa mounts buckets on keeps their keys: the plugin offers to
// import them, and keeps the one the OSS API takes.
func TestOSSFSImportsBaoTaKeys(t *testing.T) {
	h := newSHHost(t, true)
	in := startOSSFS(t, h, &fakeOSS{buckets: map[string]string{"lanyu-resource": "oss-cn-shanghai"}})
	// No key kept on the server.
	if _, err := in.Call(context.Background(), "importKeys", nil, nil); err == nil || !strings.Contains(err.Error(), "没有找到已保存的 OSS 密钥") {
		t.Fatalf("no passwd file: %v", err)
	}
	// BaoTa's mount: a stale key of one bucket, the working key of two.
	os.WriteFile(filepath.Join(h.dir, "passwd"), []byte("old:LTAIold:gone\nlanyu-resource:LTAItest:s3cret\nother:LTAItest:s3cret\n"), 0o600)
	os.WriteFile(filepath.Join(h.dir, "init"), []byte("#!/bin/bash\n#MOUNT#\nossfs lanyu-resource /www/ossfs/alioss/lanyu-resource -o passwd_file=/etc/passwd-alioss_ossfs -o url=https://oss-cn-shanghai-internal.aliyuncs.com\n"), 0o755)
	f, _ := os.OpenFile(filepath.Join(h.dir, "mounts"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("ossfs /www/ossfs/alioss/lanyu-resource fuse.ossfs rw 0 0\n")
	f.Close()
	banner := call(t, in, "list", nil)["banner"].(map[string]any)
	button := banner["button"].(map[string]any)
	if button["action"] != "importKeys" || !strings.Contains(button["confirm"].(string), "/etc/passwd-alioss_ossfs") {
		t.Fatalf("banner = %v", banner)
	}
	var logged strings.Builder
	got, err := in.Call(context.Background(), "importKeys", nil, func(s string) { logged.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if msg := got.(map[string]any)["msg"].(string); !strings.Contains(msg, "lanyu-resource、other") {
		t.Fatalf("msg = %q", msg)
	}
	if strings.Contains(logged.String(), "s3cret") || strings.Contains(fmt.Sprint(got), "s3cret") {
		t.Fatal("the secret was shown")
	}
	if h.secrets["plugin/ossfs/host/h1/accessKeySecret"] != "s3cret" || !h.roots[len(h.roots)-1] {
		t.Fatalf("secrets = %v", h.secrets)
	}
	list := call(t, in, "list", nil)
	rows := rowsOf(t, list)
	if list["banner"] != nil || len(rows) != 1 || rows[0]["mounted"] != true || rows[0]["intranet"] != true {
		t.Fatalf("after import: %#v", list)
	}
	// Only keys the API refuses: none is kept.
	h2 := newSHHost(t, true)
	in2 := startOSSFS(t, h2, &fakeOSS{buckets: map[string]string{}})
	os.WriteFile(filepath.Join(h2.dir, "passwd"), []byte("b:LTAIold:gone\n"), 0o600)
	if _, err := in2.Call(context.Background(), "importKeys", nil, nil); err == nil || !strings.Contains(err.Error(), "无法使用") {
		t.Fatalf("refused keys: %v", err)
	}
	if len(h2.secrets) != 0 {
		t.Fatal("a refused key was kept")
	}
}

// readOnlySSH runs only the plugin's read-only scripts on a real server,
// as root over SSH: anything else is refused before it reaches the server.
type readOnlySSH struct {
	client  *ssh.Client
	allowed []string
}

func (r *readOnlySSH) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	if !slices.Contains(r.allowed, script) {
		return "", "", 0, errors.New("the live test runs only read-only scripts")
	}
	s, err := r.client.NewSession()
	if err != nil {
		return "", "", 0, err
	}
	defer s.Close()
	s.Stdin = strings.NewReader(script)
	var stdout, stderr strings.Builder
	s.Stdout, s.Stderr = &stdout, &stderr
	err = s.Run("sh -s")
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitStatus(), nil
	}
	return stdout.String(), stderr.String(), 0, err
}

func (r *readOnlySSH) HTTPClient() *http.Client               { return http.DefaultClient }
func (r *readOnlySSH) SecretGet(string) (string, bool, error) { return "", false, nil }
func (r *readOnlySSH) SecretSet(string, string) error         { return nil }
func (r *readOnlySSH) HostID() string                         { return "live" }
func (r *readOnlySSH) HostTitle() string                      { return "live" }
func (r *readOnlySSH) Lang() string                           { return "zh-Hans" }

// TestOSSFSLiveBaoTaServer imports the keys of a real BaoTa server's
// mounts and lists them, read only: OSSFS_LIVE_SSH_ADDR (host:22) and
// OSSFS_LIVE_SSH_PASSWORD log in as root.
func TestOSSFSLiveBaoTaServer(t *testing.T) {
	addr, password := os.Getenv("OSSFS_LIVE_SSH_ADDR"), os.Getenv("OSSFS_LIVE_SSH_PASSWORD")
	if addr == "" || password == "" {
		t.Skip("set OSSFS_LIVE_SSH_ADDR and OSSFS_LIVE_SSH_PASSWORD to read a real BaoTa server")
	}
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.Password(password)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	p, err := pluginhost.Load("ossfs")
	if err != nil {
		t.Fatal(err)
	}
	var allowed []string
	for _, name := range []string{"scripts/status.sh", "scripts/readkeys.sh"} {
		data, _ := p.File(name)
		allowed = append(allowed, string(data))
	}
	host := &readOnlySSH{client: client, allowed: allowed}
	mem := &shHost{secrets: map[string]string{}}
	store, _ := pluginhost.OpenStore(t.TempDir())
	in, err := pluginhost.Start(p, liveHost{host, mem}, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	list := call(t, in, "list", nil)
	t.Logf("before import: banner %v, rows %d", list["banner"], len(list["rows"].([]any)))
	got := call(t, in, "importKeys", nil)
	t.Logf("import: %v", got["msg"])
	for _, row := range rowsOf(t, call(t, in, "list", nil)) {
		t.Logf("%v | %v | %v | mounted=%v intranet=%v", row["bucket"], row["path"], row["regionTitle"], row["mounted"], row["intranet"])
	}
}

// liveHost is a real server's commands with secrets in memory.
type liveHost struct {
	*readOnlySSH
	mem *shHost
}

func (l liveHost) SecretGet(key string) (string, bool, error) { return l.mem.SecretGet(key) }
func (l liveHost) SecretSet(key, value string) error          { return l.mem.SecretSet(key, value) }
func (l liveHost) SecretDelete(key string) error              { return l.mem.SecretDelete(key) }

// Deleting a bucket refuses one with files, leaving its mount, and
// unmounts an empty one from the server before deleting it.
func TestOSSFSDeletesBuckets(t *testing.T) {
	h := newSHHost(t, true)
	oss := &fakeOSS{buckets: map[string]string{"full": "oss-cn-hangzhou", "empty": "oss-cn-shanghai"}, objects: map[string]int{"full": 3}}
	in := startOSSFS(t, h, oss)
	in.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"})
	for _, b := range []map[string]any{{"bucket": "full", "region": "oss-cn-hangzhou", "path": "/data/full"}, {"bucket": "empty", "region": "oss-cn-shanghai", "path": "/data/empty"}} {
		if _, err := in.Call(context.Background(), "mount", b, nil); err != nil {
			t.Fatal(err)
		}
	}
	rows := rowsOf(t, call(t, in, "list", nil))
	if len(rows) != 2 || rows[0]["owned"] != true {
		t.Fatalf("rows = %v", rows)
	}
	row := func(name string) map[string]any {
		for _, r := range rowsOf(t, call(t, in, "list", nil)) {
			if r["bucket"] == name {
				return r
			}
		}
		return nil
	}
	if _, err := in.Call(context.Background(), "deleteBucket", row("full"), nil); err == nil || !strings.Contains(err.Error(), "不为空") {
		t.Fatalf("full bucket: %v", err)
	}
	if row("full")["mounted"] != true || len(oss.deleted) != 0 {
		t.Fatal("a bucket with files was unmounted or deleted")
	}
	var logged strings.Builder
	if _, err := in.Call(context.Background(), "deleteBucket", row("empty"), func(s string) { logged.WriteString(s) }); err != nil {
		t.Fatalf("empty bucket: %v\n%s", err, logged.String())
	}
	if len(oss.deleted) != 1 || oss.deleted[0] != "empty" {
		t.Fatalf("deleted = %v", oss.deleted)
	}
	if strings.Contains(h.read("passwd"), "empty:") || strings.Contains(h.read("init"), "ossfs empty ") || strings.Contains(h.read("mounts"), "/data/empty") {
		t.Fatalf("the deleted bucket stayed on the server: %q %q", h.read("passwd"), h.read("init"))
	}
	if !strings.Contains(h.read("passwd"), "full:") || row("empty") != nil {
		t.Fatal("the other bucket was touched, or the deleted one is still listed")
	}
	if !strings.Contains(logged.String(), "unmounted /data/empty") {
		t.Fatalf("log = %q", logged.String())
	}
	// Clearing the keys: the account's buckets are no longer listed.
	if err := in.ClearSettings(); err != nil {
		t.Fatal(err)
	}
	if len(h.secrets) != 0 {
		t.Fatalf("secrets = %v", h.secrets)
	}
	list := call(t, in, "list", nil)
	for _, r := range rowsOf(t, list) {
		if r["owned"] == true {
			t.Fatalf("buckets listed without keys: %v", r)
		}
	}
	if list["banner"] == nil {
		t.Fatal("no banner after clearing the keys")
	}
}
