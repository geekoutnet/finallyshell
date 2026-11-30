package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
)

const ComposeTemplateLimit = 1 << 20

var ErrComposeTemplateExists = errors.New("a Compose template with this name already exists")

type ComposeTemplate struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Remark    string    `json:"remark,omitempty"`
	Compose   string    `json:"compose"`
	Env       string    `json:"env,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type ComposeTemplateService struct {
	Image         string `yaml:"image"`
	ContainerName string `yaml:"container_name"`
	Ports         []any  `yaml:"ports"`
}

func ComposeTemplateServices(text string) (map[string]ComposeTemplateService, error) {
	if !ValidComposeTemplateText(text) || strings.TrimSpace(text) == "" {
		return nil, errors.New("invalid Compose YAML size or encoding")
	}
	var doc struct {
		Services map[string]ComposeTemplateService `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	if doc.Services == nil {
		return nil, errors.New("Compose YAML requires a services mapping")
	}
	return doc.Services, nil
}

func ValidComposeTemplateText(text string) bool {
	return len(text) <= ComposeTemplateLimit && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func (t ComposeTemplate) Validate() error {
	if t.Name == "" || t.Name != strings.TrimSpace(t.Name) || utf8.RuneCountInString(t.Name) > 64 || strings.ContainsFunc(t.Name, unicode.IsControl) {
		return errors.New("invalid Compose template name")
	}
	if !ValidComposeTemplateText(t.Env) || !ValidComposeTemplateText(t.Remark) {
		return errors.New("invalid Compose template environment or note")
	}
	_, err := ComposeTemplateServices(t.Compose)
	return err
}

var composeTemplatesMu sync.Mutex

type composeTemplatesFile struct {
	Version int               `json:"version"`
	Items   []ComposeTemplate `json:"templates"`
}

func composeTemplatesPath() string { return filepath.Join(Dir(), "compose-templates.json") }

func LoadComposeTemplates() ([]ComposeTemplate, error) {
	composeTemplatesMu.Lock()
	defer composeTemplatesMu.Unlock()
	return loadComposeTemplates()
}

func loadComposeTemplates() ([]ComposeTemplate, error) {
	file := composeTemplatesPath()
	raw, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var store composeTemplatesFile
	if err := json.Unmarshal(raw, &store); err != nil {
		copy := file + ".broken-" + now().Format("20060102-150405")
		if copyErr := writeFileAtomic(copy, raw); copyErr != nil {
			return nil, errors.Join(err, copyErr)
		}
		return nil, &BrokenFileError{Path: file, Copy: copy, Err: err}
	}
	if store.Version != 1 {
		return nil, errors.New("unsupported Compose template library version")
	}
	return store.Items, nil
}

// UpdateComposeTemplates serializes changes from windows, project creation and sync.
func UpdateComposeTemplates(update func([]ComposeTemplate) ([]ComposeTemplate, error)) error {
	composeTemplatesMu.Lock()
	defer composeTemplatesMu.Unlock()
	items, err := loadComposeTemplates()
	if err != nil {
		return err
	}
	next, err := update(slices.Clone(items))
	if err != nil || slices.Equal(items, next) {
		return err
	}
	if next == nil {
		next = []ComposeTemplate{}
	}
	raw, err := json.MarshalIndent(composeTemplatesFile{Version: 1, Items: next}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(composeTemplatesPath(), append(raw, '\n'))
}

func PutComposeTemplate(entry ComposeTemplate) (ComposeTemplate, error) {
	entry.Name = strings.TrimSpace(entry.Name)
	if err := entry.Validate(); err != nil {
		return entry, err
	}
	err := UpdateComposeTemplates(func(items []ComposeTemplate) ([]ComposeTemplate, error) {
		if slices.ContainsFunc(items, func(old ComposeTemplate) bool { return old.ID != entry.ID && strings.EqualFold(old.Name, entry.Name) }) {
			return nil, ErrComposeTemplateExists
		}
		entry.UpdatedAt = now().UTC()
		if entry.ID == "" {
			entry.ID, entry.CreatedAt = NewHostID(), entry.UpdatedAt
			return append(items, entry), nil
		}
		for index, old := range items {
			if old.ID == entry.ID {
				entry.CreatedAt = old.CreatedAt
				items[index] = entry
				return items, nil
			}
		}
		return nil, errors.New("the Compose template was deleted")
	})
	return entry, err
}
