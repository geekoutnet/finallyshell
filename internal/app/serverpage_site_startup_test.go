package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
	"golang.org/x/crypto/ssh"
)

func TestSiteReadOnlyStartupQueryMatchesAndDropsStaleEvidence(t *testing.T) {
	a, platform, s, privilege := siteSelectionFixture(t)
	q := &s.server.siteQueries
	s.client = &ssh.Client{}
	a.setSiteReadOnly(s, true)
	process := monitor.NginxProcess{PID: 37, StartTicks: 1234, Executable: "/synthetic/sbin/nginx", MountNamespace: "mnt:[9]"}
	other := process
	other.PID++
	s.server.sites.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{process, other}})
	if !a.selectSiteProcess(s, siteScopeFor(s), process) {
		t.Fatal("could not select the witness process")
	}
	const endpoint = "nginx.example:22"
	const fingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const openedPath = "/synthetic/conf/nginx.conf"
	const identity = "35935c1d-c3ff-4b5c-a5df-416ae87d5718\t37\t1234\t/synthetic/sbin/nginx" +
		"\tmnt:[9]\tpid:[10]\tuser:[11]\tnet:[12]\tuts:[13]\tipc:[14]\tcgroup:[15]" +
		"\t0:0:0:0\t0:0:0:0\t1\t/\t2049\t2\t/synthetic\t2049\t42\t2049\t123" +
		"\t0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	s.sshPeer = sshx.PeerIdentity{Endpoint: endpoint, Fingerprint: fingerprint}
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	dir := t.TempDir()
	t.Setenv("FINALLYSHELL_DIR", dir)
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const trustHeader = "FINALLYSHELL_NGINX_STARTUP_TRUST_V1\n"
	write("nginx-startup-trust.tsv", trustHeader+endpoint+"\t"+fingerprint+"\t"+base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))+"\n")
	observed := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	payload := "FINALLYSHELL_NGINX_STARTUP_V1\n" + endpoint + "\n" + fingerprint + "\n" + strconv.FormatInt(observed.Unix(), 10) + "\n" +
		identity + "\n" + openedPath + "\t\t" + openedPath + "\tdirect\t37\t1234\n"
	file := write("startup.witness", payload+base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(payload)))+"\n")
	calls := make(chan string, 2)
	s.server.sites.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		calls <- script
		return "FINALLYSHELL_NGINX_IDENTITY_V1\n" + identity + "\n" + identity + "\n", "", nil
	}
	answers := make(chan siteStartupHistory, 2)
	start := func() {
		t.Helper()
		if !q.readStartup(a, s, siteScopeFor(s), func() (string, error) { return file, nil }, func(status siteReadOnlyQueryStatus, result siteStartupHistory) {
			if status != siteReadOnlyQueryOK {
				t.Error("synthetic signed evidence failed verification")
			}
			answers <- result
		}) {
			t.Fatal("authorized selection was rejected")
		}
		if script := readOnlyQueryReceive(t, calls); strings.Contains(script, openedPath) {
			t.Error("the recorded path must not be opened by the live query")
		}
	}
	start()
	readOnlyQueryReceive(t, platform.posts)()
	if got := readOnlyQueryReceive(t, answers); got.path != openedPath || got.observed != observed.Format("2006-01-02 15:04:05 MST") || got.signer == "" {
		t.Fatalf("incorrect history: %+v", got)
	}
	start()
	if !a.selectSiteProcess(s, siteScopeFor(s), other) || !a.selectSiteProcess(s, siteScopeFor(s), process) {
		t.Fatal("selection did not change generations")
	}
	readOnlyQueryReceive(t, platform.posts)()
	readOnlyQueryEmpty(t, answers)

	start()
	a.settings.LockEnabled = true
	a.visibleSiteReadOnly = s
	a.LockNow()
	a.unlockApp() // Even unlocking before the callback must not revive it.
	readOnlyQueryReceive(t, platform.posts)()
	readOnlyQueryEmpty(t, answers)
	readOnlyQueryEmpty(t, privilege)
}
