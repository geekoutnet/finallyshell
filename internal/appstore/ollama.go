package appstore

import (
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"finallyshell/internal/monitor"
)

type Model struct{ Name, ID, Size, Modified string }

var modelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,249}$`)
var modelColumn = regexp.MustCompile(`\s{2,}|\t`)

func ValidModel(name string) bool {
	return modelName.MatchString(name) && !strings.Contains(name, "..")
}

func ParseModels(out string) []Model {
	var models []Model
	for line := range strings.Lines(out) {
		cols := modelColumn.Split(strings.TrimSpace(line), 4)
		if len(cols) == 4 && cols[0] != "NAME" && ValidModel(cols[0]) {
			models = append(models, Model{cols[0], cols[1], cols[2], cols[3]})
		}
	}
	return models
}

type ModelSuggestion struct{ Name, Scale string }

//go:embed ollama_models.json
var modelSuggestions []byte

func ModelSuggestions() []ModelSuggestion {
	var entries []ModelSuggestion
	_ = json.Unmarshal(modelSuggestions, &entries)
	return entries
}

func ModelCommand(cli monitor.ComposeCLI, project monitor.Compose, action, model string) (string, error) {
	if action == "list" && model == "" {
		return ExecLine(cli, project, "ollama", "ollama", action)
	}
	if !ValidModel(model) || action != "show" && action != "pull" && action != "rm" {
		return "", errors.New("invalid Ollama operation or model name")
	}
	return ExecLine(cli, project, "ollama", "ollama", action, model)
}
