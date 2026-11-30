package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"finallyshell/internal/config"
)

const composeTemplateSecretPrefix = "composeTemplate/"

func composeTemplateEnvKey(id string) string { return composeTemplateSecretPrefix + id + "/env" }

func composeTemplateEnvID(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, composeTemplateSecretPrefix)
	if !ok {
		return "", false
	}
	id, ok = strings.CutSuffix(id, "/env")
	return id, ok && id != "" && !strings.Contains(id, "/")
}

func composeTemplateListItems(entries []config.ComposeTemplate) []json.RawMessage {
	items := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		entry.Env = ""
		// The timestamp of an .env-only change must still trigger sync.
		raw, _ := json.Marshal(entry)
		items = append(items, raw)
	}
	return items
}

func applyComposeTemplateList(items []json.RawMessage) error {
	return config.UpdateComposeTemplates(func(local []config.ComposeTemplate) ([]config.ComposeTemplate, error) {
		envs := make(map[string]string, len(local))
		for _, entry := range local {
			envs[entry.ID] = entry.Env
		}
		next := make([]config.ComposeTemplate, 0, len(items))
		ids := map[string]bool{}
		for _, raw := range items {
			var entry config.ComposeTemplate
			if err := json.Unmarshal(raw, &entry); err != nil {
				return nil, err
			}
			if _, ok := composeTemplateEnvID(composeTemplateEnvKey(entry.ID)); !ok || ids[entry.ID] {
				return nil, errors.New("invalid Compose template ID")
			}
			ids[entry.ID] = true
			entry.Env = envs[entry.ID]
			if err := entry.Validate(); err != nil {
				return nil, err
			}
			next = append(next, entry)
		}
		// Give independently created, same-name templates distinct names on each device.
		slices.SortFunc(next, func(a, b config.ComposeTemplate) int { return strings.Compare(a.ID, b.ID) })
		for i := range next {
			next[i].Name = uniqueComposeTemplateName(next[i].Name, next[:i])
		}
		return next, nil
	})
}

func uniqueComposeTemplateName(base string, entries []config.ComposeTemplate) string {
	chars := []rune(strings.TrimSpace(base))
	name := strings.TrimSpace(string(chars[:min(len(chars), 64)]))
	for n := 2; slices.ContainsFunc(entries, func(entry config.ComposeTemplate) bool { return strings.EqualFold(entry.Name, name) }); n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		name = string(chars[:min(len(chars), 64-len(suffix))]) + suffix
	}
	return name
}

func composeTemplateEnv(id string) (string, bool, error) {
	entries, err := config.LoadComposeTemplates()
	for _, entry := range entries {
		if entry.ID == id {
			return entry.Env, entry.Env != "", nil
		}
	}
	return "", false, err
}

func setComposeTemplateEnv(id, env string) error {
	if !config.ValidComposeTemplateText(env) {
		return errors.New("invalid Compose template environment")
	}
	return config.UpdateComposeTemplates(func(entries []config.ComposeTemplate) ([]config.ComposeTemplate, error) {
		for i := range entries {
			if entries[i].ID == id {
				entries[i].Env = env
				break
			}
		}
		return entries, nil
	})
}
