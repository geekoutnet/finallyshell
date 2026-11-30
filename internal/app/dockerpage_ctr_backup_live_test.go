package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
	"golang.org/x/crypto/ssh"
)

func TestDockerLiveCtrBackupDownload(t *testing.T) {
	name := os.Getenv("TESTBOX_NAME")
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	credentials, address, _ := strings.Cut(spec, "@")
	user, password, _ := strings.Cut(credentials, ":")
	host, _, _ := net.SplitHostPort(address)
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || host != "127.0.0.1" || user != "tester" || !regexp.MustCompile(`^fs-testbox-[0-9]+$`).MatchString(name) {
		t.Skip("requires mutation opt-in and the tester account on a dedicated testbox copy")
	}
	client, err := ssh.Dial("tcp", address, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if actual, _, err := monitor.RunScript(ctx, client, "hostname"); err != nil || strings.TrimSpace(actual) != name {
		t.Fatal("not the selected local testbox copy")
	}
	privilege := monitor.NewPrivilege(ctx, monitor.SSHPrivilegeRunner(client), monitor.PrivilegeCredentials{
		Login: func(context.Context) []byte { return []byte(password) },
	})
	run := func(ctx context.Context, _ *ssh.Client, script string, report func(string)) (string, error) {
		return monitor.RunDockerRoot(ctx, privilege.Run, script, report)
	}
	fixture := fmt.Sprintf("/tmp/fslive-ctr-download-%x", time.Now().UnixNano())
	remote := remotefs.ShellQuote(fixture)
	if out, err := run(ctx, client, "umask 077\nmkdir -- "+remote+" && printf 'archive fixture' > "+remote+"/root-owned.tar.gz\n", nil); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if out, err := run(cleanup, client, "rm -- "+remote+"/root-owned.tar.gz && rmdir -- "+remote+"\n", nil); err != nil {
			t.Errorf("fixture cleanup: %v %s", err, out)
		}
	}()
	local := filepath.Join(t.TempDir(), "local.tar.gz")
	if err := ctrDownloadArchive(ctx, client, run, fixture, "root-owned.tar.gz", local, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "archive fixture" {
		t.Fatalf("downloaded locally: %q %v", data, err)
	}
}
