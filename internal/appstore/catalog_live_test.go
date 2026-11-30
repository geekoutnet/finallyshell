package appstore

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
	"golang.org/x/crypto/ssh"
)

func TestBuiltinCatalogInventory(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	ids := strings.Fields("adminer code-server file-browser frps gitea go-app grafana ghost halo it-tools java-app jenkins mariadb memos mongo mysql n8n nextcloud nginx-proxy-manager node-app ollama open-webui openlist php-fpm phpmyadmin portainer postgres prometheus python-app rabbitmq redis rustdesk seaweedfs uptime-kuma vaultwarden wordpress")
	version, count, err := BuiltinInventory()
	if err != nil || version != catalog.Version || count != len(catalog.Apps) || count != len(ids) {
		t.Fatalf("embedded catalog inventory: version %q, count %d, error %v", version, count, err)
	}
	for _, id := range ids {
		app := catalog.App(id)
		if app == nil {
			t.Errorf("missing %s", id)
			continue
		}
		defaults := 0
		for _, version := range app.Versions {
			if version.Default {
				defaults++
			}
		}
		if defaults != 1 || len(app.Versions) < 2 || len(app.Versions) > 4 {
			t.Errorf("%s: want 2–4 versions with one default", id)
		}
		if _, err := os.Stat(path.Join("../icons/svg", app.Icon.Lucide+".svg")); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// TestCatalogLive deploys each default on a dedicated disposable testbox clone.
// FINALLYSHELL_TESTBOX_NAME must be the exact name printed by testbox.sh clone.
// FINALLYSHELL_TESTBOX_HOST_KEY is the clone's host key fingerprint, read via
// docker exec NAME ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub.
// The Java and FastCGI fixtures need default-jdk-headless and libfcgi-bin in the clone.
func TestCatalogLive(t *testing.T) {
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || spec == "" {
		t.Skip("live tests require the testbox SSH settings and mutation opt-in")
	}
	name := os.Getenv("FINALLYSHELL_TESTBOX_NAME")
	fingerprint := os.Getenv("FINALLYSHELL_TESTBOX_HOST_KEY")
	credentials, endpoint, found := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(credentials, ":")
	host, port, err := net.SplitHostPort(endpoint)
	if !found || err != nil || host != "127.0.0.1" || user != "root" || pass == "" || port == "2222" || !strings.HasPrefix(fingerprint, "SHA256:") ||
		!regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(name) {
		t.Fatal("expected the loopback root endpoint, exact name, and host key fingerprint of a testbox clone")
	}
	client, err := ssh.Dial("tcp", endpoint, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)}, Timeout: 10 * time.Second,
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return fmt.Errorf("SSH host key does not identify the specified testbox clone")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("connect to testbox clone: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	run := func(t *testing.T, script string, timeout time.Duration) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		out, stderr, err := monitor.RunScript(ctx, client, script)
		if err != nil {
			return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
		}
		return out, nil
	}
	q := remotefs.ShellQuote
	docker := (monitor.DockerCmd{}).Line
	if got, err := run(t, "hostname", 10*time.Second); err != nil || strings.TrimSpace(got) != name {
		t.Fatal("SSH hostname does not identify the specified testbox clone")
	}
	if _, err := run(t, docker("network", "create", AppNetwork), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := run(t, docker("network", "rm", AppNetwork), 60*time.Second); err != nil {
			t.Error(err)
		}
	})
	var images sync.Map
	t.Cleanup(func() {
		images.Range(func(key, _ any) bool {
			image := key.(string)
			if _, err := run(t, docker("image", "inspect", image), 15*time.Second); err == nil {
				if _, err := run(t, docker("image", "rm", image), 120*time.Second); err != nil {
					t.Errorf("remove fixture image %s: %v", image, err)
				}
			}
			return true
		})
	})
	if _, err := run(t, "mkdir -- /tmp/apptest", 15*time.Second); err != nil {
		t.Fatal("testbox needs a fresh /tmp/apptest directory: ", err)
	}
	t.Cleanup(func() {
		if _, err := run(t, "rmdir -- /tmp/apptest", 15*time.Second); err != nil {
			t.Error(err)
		}
	})
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for index, app := range catalog.Apps {
		t.Run(app.ID, func(t *testing.T) {
			t.Parallel()
			dir := path.Join("/tmp/apptest", app.ID)
			project := "apptest-" + app.ID
			if !monitor.ValidComposeProject(project) || !strings.HasPrefix(dir, "/tmp/apptest/") {
				t.Fatal("invalid test project")
			}
			compose := func(args ...string) string {
				return "cd " + q(dir) + " && " + docker(append([]string{"compose", "--progress", "quiet", "--project-name", project}, args...)...)
			}
			files, params, secrets := catalogLiveFiles(t, app, project, dir, 28000+index*32)
			check := func(script string, timeout time.Duration) string {
				t.Helper()
				out, err := run(t, script, timeout)
				if err != nil {
					message := fmt.Sprintf("%v\n%s", err, out)
					for _, secret := range secrets {
						message = strings.ReplaceAll(message, secret, "[redacted]")
					}
					t.Fatal(message)
				}
				return out
			}
			check("mkdir -- "+q(dir), 15*time.Second)
			t.Cleanup(func() {
				if _, err := run(t, "test ! -f "+q(path.Join(dir, "compose.yaml"))+" || "+compose("down", "-v"), 120*time.Second); err != nil {
					t.Errorf("compose cleanup failed: %v", err)
				}
				if _, err := run(t, "rm -rf -- "+q(dir)+" && test ! -e "+q(dir), 60*time.Second); err != nil {
					t.Errorf("directory cleanup failed: %v", err)
				}
			})
			var script strings.Builder
			script.WriteString("set -eu\numask 022\n")
			for file, data := range files {
				if !strings.HasPrefix(file, dir+"/") || path.Clean(file) != file {
					t.Fatal("invalid fixture file path")
				}
				mode := "644"
				if file == path.Join(dir, ".env") {
					mode = "600"
				}
				fmt.Fprintf(&script, "mkdir -p -- %s\n(umask 077; printf '%%s' %s | base64 -d > %s)\nchmod %s -- %s\n",
					q(path.Dir(file)), q(base64.StdEncoding.EncodeToString(data)), q(file), q(mode), q(file))
			}
			for folder, owner := range app.Chown {
				target := path.Join(dir, folder)
				if !strings.HasPrefix(target, dir+"/") {
					t.Fatal("invalid ownership path")
				}
				fmt.Fprintf(&script, "mkdir -p -- %s\nchown -- %s %s\n", q(target), q(owner), q(target))
			}
			check(script.String(), 30*time.Second)
			check(compose("config", "-q"), 30*time.Second)
			if app.ComposeGPU != "" {
				check(compose("-f", "compose.yaml", "-f", "compose.gpu.yaml", "config", "-q"), 30*time.Second)
			}
			if app.ID == "php-fpm" {
				check(compose("-f", "compose.yaml", "-f", "files/compose.extensions.yaml", "config", "-q"), 30*time.Second)
			}
			if app.ID == "gitea" {
				sqlite := strings.Fields(check("export COMPOSE_PROFILES=sqlite3\n"+compose("config", "--services"), 30*time.Second))
				if len(sqlite) != 1 || sqlite[0] != "gitea" {
					t.Fatalf("SQLite enabled unexpected services: %v", sqlite)
				}
			}
			if app.ID == "vaultwarden" {
				// Compose quotes literal dollars when emitting a reusable model.
				token := "$argon2id$v=19$m=65540,t=3,p=4$fixture$fixture"
				tokenEnv := q(path.Join(dir, "fixture", "vaultwarden.env"))
				out := check("cp -- "+q(path.Join(dir, ".env"))+" "+tokenEnv+"\nprintf '%s\\n' "+q("ADMIN_TOKEN='"+token+"'")+" >> "+tokenEnv+"\n"+compose("--env-file", path.Join(dir, "fixture", "vaultwarden.env"), "config", "--format", "json")+" | jq -r '.services.vaultwarden.environment.ADMIN_TOKEN'", 30*time.Second)
				if strings.ReplaceAll(strings.TrimSpace(out), "$$", "$") != token {
					t.Fatal("Compose changed the Argon2 PHC string")
				}
			}
			if os.Getenv("FINALLYSHELL_CATALOG_CONFIG_ONLY") == "1" {
				t.Log("base compose and any GPU overlay validated (config only requested)")
				return
			}
			for _, image := range strings.Fields(check(compose("config", "--images"), 30*time.Second)) {
				images.Store(image, true)
			}
			if app.ID == "java-app" {
				fixture := q(path.Join(dir, "fixture"))
				check("cd "+fixture+" && javac --release 17 Main.java && jar cfe app.jar Main Main.class", 30*time.Second)
			}
			// Keep the startup deadline separate from registry transfer time.
			check(compose("pull", "--policy", "missing"), 35*time.Minute)
			check(compose("up", "-d", "--wait", "--wait-timeout", "300"), 6*time.Minute)
			running := strings.Fields(check(compose("ps", "--status", "running", "--services"), 30*time.Second))
			services := strings.Fields(check(compose("config", "--services"), 30*time.Second))
			slices.Sort(running)
			slices.Sort(services)
			if len(services) == 0 || !slices.Equal(running, services) {
				t.Fatalf("running services %v, expected %v", running, services)
			}
			if app.ID == "php-fpm" {
				out := check("SCRIPT_FILENAME="+q(path.Join(dir, "fixture", "index.php"))+" REQUEST_METHOD=GET cgi-fcgi -bind -connect "+q("127.0.0.1:"+params["FPM_PORT"]), 15*time.Second)
				if !strings.HasSuffix(strings.TrimSpace(out), "ok") {
					t.Fatalf("FastCGI did not execute the fixture: %q", out)
				}
				t.Log("FastCGI executed the PHP fixture")
			}
			if app.Web != nil {
				scheme := "http"
				if app.Web.HTTPS {
					scheme = "https"
				}
				url := scheme + "://127.0.0.1:" + params[app.Web.Param] + app.Web.Path
				probe := "for i in $(seq 1 90); do\n code=$(curl -ksS -o /dev/null -w '%{http_code}' --max-time 5 " + q(url) + " 2>/dev/null)\n case \"$code\" in 2??|3??|401) echo \"$code\"; exit 0;; esac\n sleep 2\ndone\necho \"last HTTP status: $code\" >&2\nexit 1"
				t.Logf("HTTP %s", strings.TrimSpace(check(probe, 5*time.Minute)))
			}
			for _, post := range app.Post {
				command := compose(append([]string{"exec", "-T", post.Service}, post.Exec...)...)
				// Discard output, which can include a generated administrator password.
				check("for i in $(seq 1 30); do if "+command+" >/dev/null 2>&1; then exit 0; fi; sleep 2; done; exit 1", 70*time.Second)
				t.Logf("post-install action %q passed", post.Label.In("en"))
			}
			if app.Dump != nil {
				dumpPath := q(path.Join(dir, "fixture", "db."+app.Dump.Ext))
				command := compose(append([]string{"exec", "-T", app.Dump.Service}, app.Dump.Exec...)...)
				check(command+" > "+dumpPath+" && test -s "+dumpPath, 60*time.Second)
				t.Logf("logical dump .%s passed", app.Dump.Ext)
			}
		})
	}
}

func catalogLiveFiles(t *testing.T, app *App, project, dir string, portBase int) (map[string][]byte, map[string]string, []string) {
	t.Helper()
	params := map[string]string{
		"APP_NAME": project, "VERSION": app.DefaultVersion(), "BIND_IP": "127.0.0.1",
		"CPUS": "0.0", "MEM_LIMIT": "0", "TZ": "UTC", "APP_NETWORK": AppNetwork,
	}
	files := map[string][]byte{path.Join(dir, "compose.yaml"): []byte(app.Compose)}
	if app.ComposeGPU != "" {
		files[path.Join(dir, "compose.gpu.yaml")] = []byte(app.ComposeGPU)
	}
	for name, data := range app.Files {
		files[path.Join(dir, "files", name)] = data
	}
	var secrets []string
	for _, p := range app.Params {
		value := ""
		if p.Default != nil {
			value = fmt.Sprint(p.Default)
		}
		switch {
		case p.Type == ParamPassword && p.Required && value == "":
			value = rand.Text()
			secrets = append(secrets, value)
		case p.Type == ParamPort:
			// Avoid the clone's SSH and test HTTP ports and any service defaults.
			value = strconv.Itoa(portBase + len(params))
		case p.Type == ParamPath && p.Required && value == "":
			value = path.Join(dir, "fixture")
		}
		params[p.Key] = value
	}
	catalogLiveFixtures(app.ID, dir, files, params)
	var keys []string
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var env strings.Builder
	for _, key := range keys {
		value := params[key]
		if strings.ContainsAny(value, "'\r\n\x00") {
			t.Fatalf("%s: unsupported dotenv value", key)
		}
		fmt.Fprintf(&env, "%s='%s'\n", key, value)
	}
	files[path.Join(dir, ".env")] = []byte(env.String())
	return files, params, secrets
}

func catalogLiveFixtures(id, dir string, files map[string][]byte, params map[string]string) {
	files[path.Join(dir, "fixture", "hello.txt")] = []byte("Finallyshell fixture\n")
	switch id {
	case "node-app":
		files[path.Join(dir, "fixture", "server.js")] = []byte("require('node:http').createServer((_, res) => res.end('ok')).listen(3000, '0.0.0.0')\n")
	case "go-app":
		files[path.Join(dir, "fixture", "main.go")] = []byte("package main\nimport \"net/http\"\nfunc main() { panic(http.ListenAndServe(\":8080\", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(\"ok\")) }))) }\n")
	case "java-app":
		params["JAR_PATH"] = path.Join(dir, "fixture", "app.jar")
		files[path.Join(dir, "fixture", "Main.java")] = []byte(`import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;

public class Main {
    public static void main(String[] args) throws Exception {
        var server = HttpServer.create(new InetSocketAddress(8080), 0);
        server.createContext("/", exchange -> {
            exchange.sendResponseHeaders(200, 2);
            try (var response = exchange.getResponseBody()) {
                response.write(new byte[] {111, 107});
            }
        });
        server.start();
    }
}
`)
	case "php-fpm":
		files[path.Join(dir, "fixture", "index.php")] = []byte("<?php echo 'ok';\n")
	}
	if appURL := params["HTTP_PORT"]; appURL != "" {
		for _, key := range []string{"SITE_URL", "EXTERNAL_URL", "ROOT_URL"} {
			if value, ok := params[key]; ok && value == "" {
				params[key] = "http://127.0.0.1:" + appURL
			}
		}
	}
	if id == "vaultwarden" {
		params["DOMAIN"] = "https://vaultwarden.example.test"
	}
}
