package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestInspectNginxDockerRequiresServerTime(t *testing.T) {
	for _, tt := range []struct {
		name, clockField string
		wantErr          error
	}{
		{"valid", `,"server_time":1700000000`, nil},
		{"missing", "", ErrNginxDockerReply},
		{"null", `,"server_time":null`, ErrNginxDockerReply},
		{"zero", `,"server_time":0`, ErrNginxDockerReply},
		{"negative", `,"server_time":-1`, ErrNginxDockerReply},
		{"not an integer", `,"server_time":1.5`, ErrNginxDockerReply},
		{"outside usable Unix range", `,"server_time":9223372036854775807`, ErrNginxDockerReply},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run := func(context.Context, string) (string, string, error) {
				return nginxDockerFrame + `{"code":"not_installed","generation":1,"engine_id":"engine","architecture":"amd64"` + tt.clockField + "}", "", nil
			}
			_, err := InspectNginxDocker(t.Context(), run)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestInspectNginxDockerAnchorsServerTimeBeforeRequest(t *testing.T) {
	started := time.Now()
	var dispatched time.Time
	got, err := InspectNginxDocker(t.Context(), func(context.Context, string) (string, string, error) {
		dispatched = time.Now()
		return nginxDockerFrame + `{"code":"unavailable","server_time":1700000000}`, "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ServerTime != 1700000000 {
		t.Fatalf("ServerTime = %d, want the server's clock", got.ServerTime)
	}
	if got.SampledAt.Before(started) || got.SampledAt.After(dispatched) {
		t.Fatalf("SampledAt = %v, want an anchor within [%v, %v]", got.SampledAt, started, dispatched)
	}
	if got.SampledAt == got.SampledAt.Round(0) {
		t.Fatal("SampledAt lost its monotonic clock")
	}
}

func TestNginxDockerLogsRejectOtherContainer(t *testing.T) {
	b := NginxDockerBinding{EngineID: "engine", DeploymentID: strings.Repeat("a", 32), ContainerID: strings.Repeat("b", 64),
		ImageID: "sha256:" + strings.Repeat("c", 64), Revision: strings.Repeat("d", 64), Bind: netip.MustParseAddrPort(NginxDockerDefaultBind)}
	read := func(id string, generation int) func(context.Context, string) (string, string, error) {
		return func(_ context.Context, command string) (string, string, error) {
			if !strings.HasSuffix(command, fmt.Sprintf("'logs' 'engine' '%s' '%s' '4'\n", b.DeploymentID, b.ContainerID)) {
				t.Fatal("logs query is not bound to the verified target")
			}
			return fmt.Sprintf("FINALLYSHELL_NGINX_DOCKER_V1\n{\"container_id\":%q,\"generation\":%d,\"logs\":\"fixture\"}", id, generation), "", nil
		}
	}
	if logs, err := ReadNginxDockerLogs(t.Context(), read(b.ContainerID, 4), b, 4); err != nil || logs != "fixture" {
		t.Fatalf("matching log read failed: %v", err)
	}
	for _, run := range []func(context.Context, string) (string, string, error){read(strings.Repeat("e", 64), 4), read(b.ContainerID, 5)} {
		if logs, err := ReadNginxDockerLogs(t.Context(), run, b, 4); err == nil || logs != "" {
			t.Fatal("mismatched logs exposed")
		}
	}
}
func TestNginxDockerRejectsUnsafelyScopedDispatch(t *testing.T) {
	for _, req := range []NginxDockerRequest{
		{},
		{ID: strings.Repeat("a", 32), EngineID: "engine", Action: NginxDockerStop},
		{ID: strings.Repeat("a", 32), EngineID: "engine", DeploymentID: strings.Repeat("b", 32), ContainerID: "short", Action: NginxDockerStop},
		{ID: strings.Repeat("a", 32), EngineID: "engine", DeploymentID: strings.Repeat("b", 32), ContainerID: strings.Repeat("c", 64), Revision: strings.Repeat("d", 64), Action: "rm"},
	} {
		_, err := ExecuteNginxDocker(t.Context(), func(context.Context, string) (string, string, error) {
			t.Fatal("invalid request reached SSH")
			return "", "", nil
		}, req)
		if err == nil {
			t.Fatal("invalid request returned no error")
		}
	}
}

func TestNginxDockerReceiptBindsOperationAndDigest(t *testing.T) {
	id, digest := strings.Repeat("a", 32), strings.Repeat("d", 64)
	for _, tt := range []struct {
		name, replyID, replyDigest, state, code string
		wantErr                                 bool
	}{
		{"valid", id, digest, "succeeded", "ok", false},
		{"wrong ID", strings.Repeat("b", 32), digest, "succeeded", "ok", true},
		{"wrong digest", id, strings.Repeat("c", 64), "succeeded", "ok", true},
		{"loose terminal state", id, digest, "done", "ok", true},
		{"success without success code", id, digest, "succeeded", "unknown", true},
		{"wrong code", id, digest, "failed", "injected", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run := func(_ context.Context, script string) (string, string, error) {
				if !strings.HasSuffix(script, fmt.Sprintf(" 'receipt' 'engine' '%s' '%s'\n", id, digest)) {
					t.Fatal("lookup dispatched something other than the receipt protocol")
				}
				return fmt.Sprintf("FINALLYSHELL_NGINX_DOCKER_V1\n{\"id\":%q,\"engine_id\":\"engine\",\"digest\":%q,\"state\":%q,\"code\":%q}", tt.replyID, tt.replyDigest, tt.state, tt.code), "", nil
			}
			_, err := ReadNginxDockerReceipt(t.Context(), run, "engine", id, digest)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
		})
	}
}
