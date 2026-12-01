package app

import (
	"strings"
	"testing"

	"finallyshell/internal/monitor"
)

func TestSiteManagedFormChangesOnlySelectedSite(t *testing.T) {
	a := monitor.NginxDockerSite{ID: "a", Enabled: true, NginxManagedSite: monitor.NginxManagedSite{
		Names: []string{"a.example.invalid"}, Routes: []monitor.NginxManagedRoute{{Kind: "static", Path: "/", Target: monitor.NginxDockerStaticRoot}},
	}}
	b := monitor.NginxDockerSite{ID: "b", Enabled: true, NginxManagedSite: monitor.NginxManagedSite{
		Names: []string{"b.example.invalid"}, Routes: []monitor.NginxManagedRoute{{Kind: "redirect", Path: "/", Target: "https://elsewhere.invalid"}},
	}}
	status := monitor.NginxDockerOverview{Generation: 14, Binding: &monitor.NginxDockerBinding{Revision: strings.Repeat("b", 64)}, Sites: []monitor.NginxDockerSite{a, b}}
	form := newSiteManagedForm(status, &b)
	if form == nil {
		t.Fatal("simple redirect cannot be edited")
	}
	form.names = "docs.example.invalid, help.example.invalid"
	revised, err := form.apply(status)
	if err != nil || !strings.Contains(revised[1].NginxManagedSite.Names[1], "help.example.invalid") || revised[0].NginxManagedSite.Names[0] != a.NginxManagedSite.Names[0] ||
		status.Sites[1].NginxManagedSite.Names[0] != "b.example.invalid" {
		t.Fatalf("form did not create an independent edit: %v, %v", revised, err)
	}
	status.Generation++
	if _, err := form.apply(status); err == nil {
		t.Fatal("form overwrote a newer generation")
	}
}

func TestSiteManagedFormCannotFlattenMultipleRoutes(t *testing.T) {
	v := monitor.NginxDockerOverview{Binding: &monitor.NginxDockerBinding{}}
	site := monitor.NginxDockerSite{ID: "complex", NginxManagedSite: monitor.NginxManagedSite{Routes: []monitor.NginxManagedRoute{{Path: "/"}, {Path: "/api/"}}}}
	if form := newSiteManagedForm(v, &site); form != nil {
		t.Fatal("form silently flattened routes")
	}
}
