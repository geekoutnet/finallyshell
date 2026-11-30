package cloudsync

import (
	"encoding/json"
	"testing"
)

func TestComposeTemplatesMergeOldBuildAndDeletion(t *testing.T) {
	entry := json.RawMessage(`{"id":"sample","name":"Sample","compose":"services: {}"}`)
	base := &Payload{Lists: map[string][]json.RawMessage{ListComposeTemplates: {entry}}}
	old := &Payload{Lists: NewLists()}
	if merged, _ := Merge(base, old, base); len(merged.Lists[ListComposeTemplates]) != 1 {
		t.Fatal("older build removed a template")
	}
	empty := &Payload{Lists: map[string][]json.RawMessage{ListComposeTemplates: {}}}
	if Equal(old, empty) {
		t.Fatal("unknown library compared equal to explicit deletion")
	}
	merged, _ := Merge(base, empty, old)
	if list, ok := merged.Lists[ListComposeTemplates]; !ok || list == nil || len(list) != 0 {
		t.Fatalf("deleted library marker lost: %+v", merged.Lists)
	}
}
