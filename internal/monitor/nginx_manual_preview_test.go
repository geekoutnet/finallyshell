package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func manualPreviewFrame(text string) string {
	return fmt.Sprintf("NGINX_MANUAL_PREVIEW_V1 %d\n%s", len(text), text)
}

func TestReadNginxManualConfigExactText(t *testing.T) {
	const file = "/opt/custom/nginx/conf.d/site+80.conf"
	for _, text := range []string{
		"# 中文\r\n\tinclude /etc/nginx/private/*.conf;\nssl_certificate_key /etc/nginx/private/tls.key;",
		"location / {\n    proxy_set_header # forwarding metadata\n        'X-Trace-ID'\n        \"$request_id\";\n}",
		"", strings.Repeat("#", SystemEditLimit),
	} {
		calls := 0
		got, err := ReadNginxManualConfig(t.Context(), func(_ context.Context, script string) (string, string, error) {
			calls++
			if !strings.Contains(script, "exec '/usr/bin/python3' '-I' '-S'") || !strings.HasSuffix(script, "'"+file+"'\n") {
				t.Fatal("expected only the fixed reader with the explicit quoted path")
			}
			return manualPreviewFrame(text), "", nil
		}, file)
		if err != nil || got != text || calls != 1 {
			t.Fatalf("did not preserve exact text: got %d bytes, %d calls, err %v", len(got), calls, err)
		}
	}
}

func TestReadNginxManualConfigRejectsPathBeforeSSH(t *testing.T) {
	for _, file := range []string{
		"", "site.conf", "~/site.conf", "/", "/tmp/site", "/tmp/site.conf/", "/tmp/./site.conf",
		"/tmp/one/../site.conf", "/tmp//site.conf", "//etc/nginx/site.conf", "/tmp/*.conf", "/tmp/x';false;'.conf",
		"/tmp/hidden\x00.conf", "/tmp/hidden\n.conf", "/tmp/hidden\x1b.conf", "/tmp/" + strings.Repeat("x", 1024) + ".conf",
		"/proc/self/site.conf", "/sys/fs/site.conf", "/dev/shm/site.conf", "/home/user/.ssh/site.conf", "/home/user/.aws/site.conf",
		"/etc/nginx/private/site.conf", "/etc/nginx/Credentials.conf", "/run/secrets/site.conf", "/etc/nginx/.htpasswd.conf",
		"/etc/nginx/privkey.conf", "/etc/nginx/site.key.conf", "/etc/nginx/secret_token.conf",
	} {
		t.Run(file, func(t *testing.T) {
			got, err := ReadNginxManualConfig(t.Context(), func(context.Context, string) (string, string, error) {
				t.Fatal("unsafe path reached SSH")
				return "", "", nil
			}, file)
			if got != "" || err == nil {
				t.Fatal("expected an error and no preview")
			}
		})
	}
}

func TestReadNginxManualConfigFailsClosed(t *testing.T) {
	const stdoutMarker = "fixture-stdout-sensitive"
	const stderrMarker = "fixture-stderr-sensitive"
	const errMarker = "fixture-error-sensitive"
	const credentialMarker = "fixture-credential-value"
	for _, tc := range []struct {
		name, stdout, stderr string
		runErr               error
	}{
		{name: "no frame"},
		{name: "unframed", stdout: stdoutMarker},
		{name: "shell chatter", stdout: stdoutMarker + "\n" + manualPreviewFrame("# site\n")},
		{name: "bad frame length", stdout: "NGINX_MANUAL_PREVIEW_V1 03\nabc"},
		{name: "truncated frame", stdout: "NGINX_MANUAL_PREVIEW_V1 100\n" + stdoutMarker},
		{name: "trailing output", stdout: manualPreviewFrame("# site\n") + stdoutMarker},
		{name: "too large", stdout: manualPreviewFrame(strings.Repeat("a", SystemEditLimit+1))},
		{name: "non UTF-8", stdout: manualPreviewFrame("\xff" + stdoutMarker)},
		{name: "NUL", stdout: manualPreviewFrame("\x00" + stdoutMarker)},
		{name: "escape", stdout: manualPreviewFrame("\x1b" + stdoutMarker)},
		{name: "DEL", stdout: manualPreviewFrame("\x7f" + stdoutMarker)},
		{name: "C1 control", stdout: manualPreviewFrame("\u0085" + stdoutMarker)},
		{name: "bidi override", stdout: manualPreviewFrame(string(rune(0x202e)) + stdoutMarker)},
		{name: "private key", stdout: manualPreviewFrame("-----BEGIN OPENSSH PRIVATE KEY-----\n" + credentialMarker)},
		{name: "putty private key", stdout: manualPreviewFrame("PuTTY-User-Key-File-3: " + credentialMarker)},
		{name: "htpasswd hash", stdout: manualPreviewFrame("test:$apr1$" + credentialMarker)},
		{name: "htpasswd PLAIN", stdout: manualPreviewFrame("alice:{PLAIN}" + credentialMarker + "\n")},
		{name: "credential header", stdout: manualPreviewFrame("proxy_set_header Authorization 'Basic " + credentialMarker + "';")},
		{name: "multiline basic authorization", stdout: manualPreviewFrame("proxy_set_header 'Authorization'\n    \"Basic " + credentialMarker + "\";")},
		{name: "multiline bearer authorization", stdout: manualPreviewFrame("proxy_set_header\r\n    \"Authorization\"\r\n    'Bearer " + credentialMarker + "';")},
		{name: "comment before authorization", stdout: manualPreviewFrame("location / {\n    proxy_set_header # forwarding metadata\n        \"Authorization\"\n        \"Basic " + credentialMarker + "\";\n}")},
		{name: "variable authorization", stdout: manualPreviewFrame("proxy_set_header 'Authorization'\n    \"$http_authorization\";")},
		{name: "empty authorization", stdout: manualPreviewFrame("proxy_set_header \"Authorization\"\n    '';")},
		{name: "unterminated quote", stdout: manualPreviewFrame("proxy_set_header X-Trace-ID '" + stdoutMarker)},
		{name: "credential directive", stdout: manualPreviewFrame("client_secret " + credentialMarker + ";")},
		{name: "credential in URL", stdout: manualPreviewFrame("proxy_pass http://user:" + credentialMarker + "@invalid;")},
		{name: "stderr", stdout: manualPreviewFrame(stdoutMarker), stderr: stderrMarker},
		{name: "whitespace stderr", stdout: manualPreviewFrame(stdoutMarker), stderr: "\n"},
		{name: "partial stdout and execution error", stdout: "NGINX_MANUAL_PREVIEW_V1 100\n" + stdoutMarker, stderr: stderrMarker, runErr: errors.New(errMarker)},
		{name: "complete stdout and execution error", stdout: manualPreviewFrame(stdoutMarker), runErr: errors.New(errMarker)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadNginxManualConfig(t.Context(), func(context.Context, string) (string, string, error) {
				return tc.stdout, tc.stderr, tc.runErr
			}, "/tmp/site.conf")
			if got != "" || err == nil {
				t.Fatal("expected a refusal with no preview")
			}
			for _, marker := range []string{stdoutMarker, stderrMarker, errMarker, credentialMarker} {
				if strings.Contains(err.Error(), marker) || (tc.runErr != nil && errors.Is(err, tc.runErr)) {
					t.Fatal("error included runner output or execution error")
				}
			}
		})
	}
}

func TestReadNginxManualConfigUnavailable(t *testing.T) {
	got, err := ReadNginxManualConfig(t.Context(), func(context.Context, string) (string, string, error) {
		return "NGINX_MANUAL_PREVIEW_V1 unavailable\n", "", nil
	}, "/tmp/site.conf")
	if got != "" || !errors.Is(err, ErrNginxManualPreviewUnavailable) {
		t.Fatal("expected unavailability with no preview")
	}
}

func TestReadNginxManualConfigCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, err := ReadNginxManualConfig(ctx, func(runCtx context.Context, _ string) (string, string, error) {
		if runCtx != ctx {
			t.Fatal("runner did not receive the caller's context")
		}
		cancel()
		return manualPreviewFrame("# fixture\n"), "", nil
	}, "/tmp/site.conf")
	if got != "" || !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation with no preview")
	}
}

func TestReadNginxManualConfigLinuxReader(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires a Linux fixture")
	}
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("requires /usr/bin/python3 in the Linux fixture")
	}
	dir := t.TempDir()
	write := func(name, data string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	fifo := filepath.Join(dir, "pipe.conf")
	if err := exec.CommandContext(t.Context(), "/usr/bin/mkfifo", "--", fifo).Run(); err != nil {
		t.Fatal(err)
	}
	original := "# 中文\r\n\tinclude " + fifo + ";\ninclude missing.conf;"
	valid := write("site.conf", original)
	link := filepath.Join(dir, "symlink.conf")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(dir, "linked-dir")
	if err := os.Symlink(dir, linkedDir); err != nil {
		t.Fatal(err)
	}
	confDir := filepath.Join(dir, "directory.conf")
	if err := os.Mkdir(confDir, 0700); err != nil {
		t.Fatal(err)
	}
	hardlink := filepath.Join(dir, "hardlink.conf")
	if err := os.Link(write("multi.conf", "# other\n"), hardlink); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "sock.conf")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	for _, tc := range []struct {
		name, file, want string
		reject           bool
	}{
		{name: "literal include", file: valid, want: original},
		{name: "empty", file: write("empty.conf", "")},
		{name: "at limit", file: write("limit.conf", strings.Repeat("#", SystemEditLimit)), want: strings.Repeat("#", SystemEditLimit)},
		{name: "symlink", file: link, reject: true},
		{name: "symlink parent", file: filepath.Join(linkedDir, "site.conf"), reject: true},
		{name: "directory", file: confDir, reject: true},
		{name: "hardlink", file: hardlink, reject: true},
		{name: "FIFO", file: fifo, reject: true},
		{name: "socket", file: socket, reject: true},
		{name: "missing", file: filepath.Join(dir, "missing.conf"), reject: true},
		{name: "too large", file: write("large.conf", strings.Repeat("#", SystemEditLimit+1)), reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, err := ReadNginxManualConfig(ctx, func(ctx context.Context, script string) (string, string, error) {
				cmd := exec.CommandContext(ctx, "/bin/sh", "-s")
				cmd.Stdin = strings.NewReader(script)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				stdout, err := cmd.Output()
				if tc.reject && (len(stdout) != 0 || stderr.Len() != 0 || err == nil) {
					t.Fatal("unsafe object produced output or exited successfully")
				}
				return string(stdout), stderr.String(), err
			}, tc.file)
			if ctx.Err() != nil {
				t.Fatal("reader did not finish promptly")
			}
			if got != tc.want || (err != nil) != tc.reject {
				t.Fatalf("got %d bytes and err %v, want %d bytes, reject %t", len(got), err, len(tc.want), tc.reject)
			}
		})
	}
}
