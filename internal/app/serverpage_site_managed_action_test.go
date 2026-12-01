package app

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
)

func TestSiteManagedConfirmationUsesServerClock(t *testing.T) {
	status := monitor.NginxDockerOverview{Code: "not_installed", EngineID: "engine-1", Architecture: "amd64", Generation: 1,
		ServerTime: time.Now().Add(-4 * time.Hour).Unix(), SampledAt: time.Now()}
	req, err := newSiteManagedRequest(status, monitor.NginxDockerInstall, "", nil)
	if err != nil || req.NotAfter < status.ServerTime || req.NotAfter > status.ServerTime+120 || !siteManagedMatches(status, req) {
		t.Fatalf("confirmation used the local wall clock or an invalid deadline: %v", err)
	}
	status.SampledAt = time.Now().Add(-3 * time.Minute)
	if siteManagedMatches(status, req) {
		t.Fatal("expired observation still authorized dispatch")
	}
}

func TestSiteManagedRequestBindsConfirmation(t *testing.T) {
	binding := &monitor.NginxDockerBinding{EngineID: "engine-1", DeploymentID: strings.Repeat("a", 32), ContainerID: strings.Repeat("b", 64),
		ImageID: "sha256:" + strings.Repeat("c", 64), Revision: strings.Repeat("d", 64), Bind: netip.MustParseAddrPort(monitor.NginxDockerDefaultBind), Running: true}
	status := monitor.NginxDockerOverview{EngineID: binding.EngineID, Architecture: "amd64", Generation: 7, Code: "ok", Binding: binding,
		ServerTime: time.Now().Unix(), SampledAt: time.Now()}
	req, err := newSiteManagedRequest(status, monitor.NginxDockerStop, "", nil)
	if err != nil || !siteManagedMatches(status, req) || req.ContainerID != binding.ContainerID || !req.Running {
		t.Fatalf("stop was not anchored to the confirmed deployment: %v", err)
	}
	changed := *binding
	changed.ContainerID = strings.Repeat("e", 64)
	for _, alter := range []func(*monitor.NginxDockerOverview){
		func(v *monitor.NginxDockerOverview) { v.Binding = &changed },
		func(v *monitor.NginxDockerOverview) { v.Generation++ },
		func(v *monitor.NginxDockerOverview) { v.Pending = req.ID },
		func(v *monitor.NginxDockerOverview) { v.Code = "drifted" },
	} {
		other := status
		alter(&other)
		if siteManagedMatches(other, req) {
			t.Fatal("confirmation accepted after its target changed")
		}
	}
	if _, err := newSiteManagedRequest(status, monitor.NginxDockerInstall, "", nil); err == nil {
		t.Fatal("existing deployment was offered install")
	}
	if _, err := newSiteManagedRequest(status, monitor.NginxDockerStart, "", nil); err == nil {
		t.Fatal("already running deployment was offered start")
	}
}

func TestSiteManagedInstallRejectsUnspecifiedAndPrivilegedBind(t *testing.T) {
	status := monitor.NginxDockerOverview{Code: "not_installed", EngineID: "engine-1", Architecture: "amd64", Generation: 1,
		ServerTime: time.Now().Unix(), SampledAt: time.Now()}
	for _, bind := range []string{"0.0.0.0:18080", "127.0.0.1:80", "::1:18080"} {
		if _, err := newSiteManagedRequest(status, monitor.NginxDockerInstall, bind, nil); err == nil {
			t.Fatalf("installation accepted %q", bind)
		}
	}
	req, err := newSiteManagedRequest(status, monitor.NginxDockerInstall, "", nil)
	if err != nil || req.ID != req.DeploymentID || req.Bind.String() != monitor.NginxDockerDefaultBind || !siteManagedMatches(status, req) {
		t.Fatalf("default install did not bind the new deployment: %+v, %v", req, err)
	}
}
