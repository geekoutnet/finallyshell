package cloudsync

import (
	"encoding/json"
	"testing"
)

func TestPluginSettingsSurviveOlderBuilds(t *testing.T) {
	setting := json.RawMessage(`{"id":"ossfs/h1/accessKeyId","value":"LTAI"}`)
	key := PluginSecretPrefix + "ossfs/host/h1/accessKeySecret"
	base := &Payload{
		Lists:   map[string][]json.RawMessage{ListPluginSettings: {setting}},
		Secrets: map[string]string{key: "s3cret", "host/h1/password": "pw"},
	}
	// A build without plugins syncs its passwords, none of the plugins'.
	old := &Payload{Lists: NewLists(), Secrets: map[string]string{"host/h1/password": "pw"}}
	merged, _ := Merge(base, old, base)
	if len(merged.Lists[ListPluginSettings]) != 1 || merged.Secrets[key] != "s3cret" {
		t.Fatalf("an older build deleted the plugins' settings: %+v %v", merged.Lists, merged.Secrets)
	}
	merged, _ = Merge(base, base, old)
	if len(merged.Lists[ListPluginSettings]) != 1 || merged.Secrets[key] != "s3cret" {
		t.Fatalf("an older build's remote deleted the plugins' settings: %+v %v", merged.Lists, merged.Secrets)
	}
	// A build with plugins that deleted them deletes them everywhere.
	cleared := &Payload{Lists: map[string][]json.RawMessage{ListPluginSettings: {}}, Secrets: map[string]string{"host/h1/password": "pw"}}
	merged, _ = Merge(base, cleared, base)
	if list, ok := merged.Lists[ListPluginSettings]; !ok || len(list) != 0 || merged.Secrets[key] != "" {
		t.Fatalf("deletion lost: %+v %v", merged.Lists, merged.Secrets)
	}
	// A new setting from one side reaches the other.
	added := &Payload{
		Lists:   map[string][]json.RawMessage{ListPluginSettings: {setting, json.RawMessage(`{"id":"ossfs/h2/accessKeyId","value":"LTAI2"}`)}},
		Secrets: map[string]string{key: "s3cret", "host/h1/password": "pw", PluginSecretPrefix + "ossfs/host/h2/accessKeySecret": "two"},
	}
	merged, _ = Merge(base, base, added)
	if len(merged.Lists[ListPluginSettings]) != 2 || merged.Secrets[PluginSecretPrefix+"ossfs/host/h2/accessKeySecret"] != "two" {
		t.Fatalf("addition lost: %+v %v", merged.Lists, merged.Secrets)
	}
}
