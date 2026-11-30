package monitor

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These literals describe the producer's wire format independently of the verifier.
const (
	startupWitnessMagic = "FINALLYSHELL_NGINX_STARTUP_V1\n"
	startupProbeMagic   = "FINALLYSHELL_NGINX_IDENTITY_V1\n"
	startupEndpoint     = "nginx.example:22"
	startupFingerprint  = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	startupObserved     = "1796000000"
	startupPath         = "/www/server/nginx/conf/nginx.conf"
	startupIdentityLine = "35935c1d-c3ff-4b5c-a5df-416ae87d5718\t37\t1234\t/www/server/nginx/sbin/nginx" +
		"\tmnt:[9]\tpid:[10]\tuser:[11]\tnet:[12]\tuts:[13]\tipc:[14]\tcgroup:[15]" +
		"\t0:0:0:0\t0:0:0:0\t1\t/\t2049\t2\t/www/server/nginx\t2049\t42\t2049\t123" +
		"\t0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	startupConfigLine = startupPath + "\t/www/server/nginx\tconf/nginx.conf\tdaemonized\t36\t1233"
	startupPayload    = startupWitnessMagic + startupEndpoint + "\n" + startupFingerprint + "\n" +
		startupObserved + "\n" + startupIdentityLine + "\n" + startupConfigLine + "\n"
)

func startupTestSign(payload string) ([]byte, ed25519.PublicKey) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	signature := base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(payload)))
	return []byte(payload + signature + "\n"), key.Public().(ed25519.PublicKey)
}

func startupTestProcess() NginxProcess {
	return NginxProcess{PID: 37, StartTicks: 1234, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[9]"}
}

func TestNginxStartupEvidenceVerifiedHistory(t *testing.T) {
	data, key := startupTestSign(startupPayload)
	observed := time.Unix(1796000000, 0).UTC()
	got, err := VerifyNginxStartupEvidence(data, startupEndpoint, startupFingerprint, key, observed.Add(time.Minute), time.Minute)
	if err != nil {
		t.Fatalf("verify signed history: %v", err)
	}
	if !got.ObservedAt.Equal(observed) || got.MainConfigPath != startupPath || got.Identity.NginxProcess != startupTestProcess() ||
		got.Identity.BootID != "35935c1d-c3ff-4b5c-a5df-416ae87d5718" || got.Identity.PIDNamespace != "pid:[10]" ||
		got.Identity.Root.Inode != 2 || got.Identity.WorkingDirectory.Inode != 42 || got.Identity.ExecutableInode != 123 ||
		got.Options.Prefix != "/www/server/nginx" || got.Options.Config != "conf/nginx.conf" ||
		got.Daemon.Mode != "daemonized" || got.Daemon.LauncherPID != 36 || got.Daemon.LauncherStartTicks != 1233 {
		t.Fatalf("incorrect verified history: %+v", got)
	}
}

func TestNginxStartupEvidenceRejectsUntrustedOrAmbiguousRecords(t *testing.T) {
	data, key := startupTestSign(startupPayload)
	otherKey := ed25519.NewKeyFromSeed([]byte(strings.Repeat("x", ed25519.SeedSize))).Public().(ed25519.PublicKey)
	observed := time.Unix(1796000000, 0)
	alter := func(old, new string) []byte {
		signed, _ := startupTestSign(strings.Replace(startupPayload, old, new, 1))
		return signed
	}
	badSignature := []byte(strings.Replace(string(data), startupPath, "/etc/nginx/nginx.conf", 1))
	for _, tc := range []struct {
		name                  string
		data                  []byte
		endpoint, fingerprint string
		key                   ed25519.PublicKey
		now                   time.Time
		age                   time.Duration
	}{
		{"unsigned", []byte(startupPayload), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"tampered", badSignature, startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"wrong endpoint", data, "other.example:22", startupFingerprint, key, observed, time.Minute},
		{"wrong host key", data, startupEndpoint, "SHA256:" + strings.Repeat("B", 42) + "A", key, observed, time.Minute},
		{"wrong witness key", data, startupEndpoint, startupFingerprint, otherKey, observed, time.Minute},
		{"missing witness key", data, startupEndpoint, startupFingerprint, nil, observed, time.Minute},
		{"expired", data, startupEndpoint, startupFingerprint, key, observed.Add(time.Minute + time.Nanosecond), time.Minute},
		{"future", data, startupEndpoint, startupFingerprint, key, observed.Add(-time.Nanosecond), time.Minute},
		{"missing time", data, startupEndpoint, startupFingerprint, key, time.Time{}, time.Minute},
		{"missing max age", data, startupEndpoint, startupFingerprint, key, observed, 0},
		{"duplicate line", alter(startupConfigLine, startupConfigLine+"\n"+startupConfigLine), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"extra config column", alter(startupConfigLine, startupConfigLine+"\t/etc/other.conf"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"extra argv", alter("\tdaemonized", "\t-g secret\tdaemonized"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"unsupported version", alter("STARTUP_V1", "STARTUP_V2"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"noncanonical time", alter(startupObserved, "0"+startupObserved), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"noncanonical path", alter(startupPath, "/www/server//nginx/conf/nginx.conf"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"noncanonical PID", alter("\t37\t1234", "\t037\t1234"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"noncanonical namespace", alter("pid:[10]", "pid:[010]"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"missing cwd", alter("\t/www/server/nginx\t2049\t42", "\t\t2049\t42"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"bad daemon relation", alter("daemonized\t36\t1233", "daemonized\t37\t1233"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"bad direct relation", alter("daemonized\t36\t1233", "direct\t37\t1233"), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"oversized", alter(startupPath, "/"+strings.Repeat("x", 24*1024)), startupEndpoint, startupFingerprint, key, observed, time.Minute},
		{"trailing data", append(append([]byte(nil), data...), '\n'), startupEndpoint, startupFingerprint, key, observed, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := VerifyNginxStartupEvidence(tc.data, tc.endpoint, tc.fingerprint, tc.key, tc.now, tc.age)
			if !errors.Is(err, ErrNginxStartupEvidenceInvalid) || got != (VerifiedNginxStartupEvidence{}) {
				t.Fatalf("invalid evidence exposed history: %+v, %v", got, err)
			}
		})
	}
}

func TestNginxStartupIdentityMatchesSelectedProcess(t *testing.T) {
	var command string
	got, err := ReadNginxStartupIdentity(t.Context(), func(_ context.Context, cmd string) (string, string, error) {
		command = cmd
		return startupProbeMagic + startupIdentityLine + "\n" + startupIdentityLine + "\n", "", nil
	}, startupTestProcess())
	if err != nil || got.NginxProcess != startupTestProcess() || got.WorkingDirectory.Inode != 42 {
		t.Fatalf("probe: %+v, %v", got, err)
	}
	if !strings.Contains(command, "/usr/bin/python3") || !strings.Contains(command, strconv.Itoa(got.PID)) || strings.Contains(command, got.Executable) {
		t.Fatal("probe must invoke its fixed program with only the selected numeric PID")
	}
}

func TestNginxStartupIdentityAllowsSelectedCustomExecutableName(t *testing.T) {
	process := startupTestProcess()
	process.Executable += " custom' $name"
	line := strings.Replace(startupIdentityLine, startupTestProcess().Executable, process.Executable, 1)
	got, err := ReadNginxStartupIdentity(t.Context(), func(_ context.Context, command string) (string, string, error) {
		if strings.Contains(command, process.Executable) || !strings.HasSuffix(command, " '"+strconv.Itoa(process.PID)+"' 2>/dev/null") {
			t.Fatal("the selected path must never be interpolated into the SSH command")
		}
		return startupProbeMagic + line + "\n" + line + "\n", "", nil
	}, process)
	if err != nil || got.NginxProcess != process {
		t.Fatalf("read-only title-checked candidate with custom executable name: %+v, %v", got, err)
	}
}

func TestNginxStartupIdentityRejectsMismatchOrIncompleteProbe(t *testing.T) {
	other := strings.Replace(startupIdentityLine, "\t37\t1234", "\t38\t1234", 1)
	changed := strings.Replace(startupIdentityLine, "\t2049\t123\t", "\t2049\t124\t", 1)
	for _, tc := range []struct {
		name, a, b, diagnostics string
		runErr                  error
	}{
		{name: "selected A observed B", a: other, b: other},
		{name: "changed identity", a: startupIdentityLine, b: changed},
		{name: "one observation", a: startupIdentityLine},
		{name: "duplicate observation", a: startupIdentityLine, b: startupIdentityLine + "\n" + startupIdentityLine},
		{name: "warning", a: startupIdentityLine, b: startupIdentityLine, diagnostics: "private diagnostic"},
		{name: "permission failure", a: startupIdentityLine, b: startupIdentityLine, runErr: errors.New("private diagnostic")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadNginxStartupIdentity(t.Context(), func(context.Context, string) (string, string, error) {
				return startupProbeMagic + tc.a + "\n" + tc.b + "\n", tc.diagnostics, tc.runErr
			}, startupTestProcess())
			if !errors.Is(err, ErrNginxStartupIdentityUnavailable) || got != (NginxStartupIdentity{}) {
				t.Fatalf("invalid probe exposed identity: %+v, %v", got, err)
			}
		})
	}
}
