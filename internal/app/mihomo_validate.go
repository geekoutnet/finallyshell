package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
)

var (
	mihomoRender        = mihomo.Render
	mihomoCheck         = mihomo.Check
	mihomoValidationDir = os.MkdirTemp
)

const mihomoRejectedEntry = "rejected by the pinned mihomo kernel"

var errMihomoCheck = errors.New("mihomo configuration validation failed")

// The process used by -t is separate from the runtime. Render gives it only
// the converted nodes, with no listeners, and Check's raw output stays here.
func checkMihomoEntries(ctx context.Context, executable string, result *subscription.Result) error {
	var entries []*subscription.Entry
	var nodes []*config.MihomoNode
	for _, entry := range result.Entries {
		if entry.OK() {
			entries = append(entries, entry)
			nodes = append(nodes, &config.MihomoNode{ID: config.NewMihomoNodeID(), Type: entry.Type, Proxy: entry.Proxy})
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	dir, err := mihomoValidationDir("", "finallyshell-mihomo-check-*")
	if err != nil {
		return errMihomoCheck
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "config.yaml")
	check := func(nodes []*config.MihomoNode) (accepted bool, err error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		data, err := mihomoRender(nodes, nil, nil, 0, mihomo.Credentials{})
		if err != nil {
			return false, errMihomoCheck
		}
		// Render also serves the managed runtime. The check process
		// does not need its control socket, even on an ephemeral port.
		var document map[string]json.RawMessage
		if json.Unmarshal(data, &document) != nil || document == nil {
			return false, errMihomoCheck
		}
		delete(document, "external-controller")
		delete(document, "secret")
		data, err = json.Marshal(document)
		if err != nil || os.WriteFile(file, data, 0o600) != nil {
			return false, errMihomoCheck
		}
		if err := mihomoCheck(ctx, executable, dir, file); err != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	if ok, err := check(nodes); ok || err != nil {
		return err
	}
	var valid []*config.MihomoNode
	for i, n := range nodes {
		ok, err := check(nodes[i : i+1])
		if err != nil {
			return err
		}
		if ok {
			valid = append(valid, n)
		} else {
			entries[i].Problem = mihomoRejectedEntry
		}
	}
	if len(valid) > 1 {
		if ok, err := check(valid); !ok || err != nil {
			return errMihomoCheck
		}
	}
	return nil
}

// Preview state and a validation worker may hold different snapshots of a
// result. Only Problem changes, so the immutable proxy maps can be shared.
func cloneMihomoResult(r *subscription.Result) *subscription.Result {
	clone := *r
	clone.Entries = make([]*subscription.Entry, len(r.Entries))
	for i, e := range r.Entries {
		entry := *e
		clone.Entries[i] = &entry
	}
	return &clone
}

func mihomoEntryAddress(e *subscription.Entry) string {
	return mihomoDisplayAddress(e.Server, e.Port)
}

func mihomoHasEntries(result *subscription.Result) bool {
	for _, entry := range result.Entries {
		if entry.OK() {
			return true
		}
	}
	return false
}
