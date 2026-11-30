package appstore

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"finallyshell/internal/monitor"
)

const ManifestFile = ".finallyshell-app.json"

type Dependency struct {
	Project, Directory, Kind, Database, User string
}

type Installed struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	CatalogVersion string            `json:"catalogVersion"`
	Source         string            `json:"source,omitempty"`
	BaotaAppName   string            `json:"baotaAppName,omitempty"`
	Directory      string            `json:"directory,omitempty"`
	Domain         string            `json:"domain,omitempty"`
	Params         map[string]string `json:"params,omitempty"`
	Secrets        []string          `json:"secrets,omitempty"`
	GPU            bool              `json:"gpu,omitempty"`
	Created        time.Time         `json:"created"`
	Marker         string            `json:"marker,omitempty"`
	Dependencies   []Dependency      `json:"dependencies,omitempty"`
}

func NewInstalled(app *App, rendered Rendered, catalogVersion, domain, marker string, now time.Time) Installed {
	return Installed{
		ID: app.ID, Name: rendered.Values["APP_NAME"], Version: rendered.Values["VERSION"],
		CatalogVersion: catalogVersion, Source: app.Source, BaotaAppName: app.BaotaAppName, Domain: domain, GPU: len(rendered.Compose) == 2,
		Created: now.UTC(), Marker: marker, Params: maps.Clone(rendered.Values), Secrets: slices.Clone(rendered.Secrets),
	}
}

func (i Installed) Encode() ([]byte, error) {
	if !idPattern.MatchString(i.ID) || !monitor.ValidComposeProject(i.Name) || i.Version == "" ||
		i.Marker != "" && !monitor.ValidName(i.Marker) || i.Directory != "" && !monitor.ValidComposeDirectory(i.Directory) ||
		i.BaotaAppName != "" && (i.Source == "" || i.ID != baotaAppID(i.BaotaAppName)) {
		return nil, errors.New("invalid application registration")
	}
	i.Params = maps.Clone(i.Params)
	for _, key := range i.Secrets {
		delete(i.Params, key)
	}
	if i.Params != nil {
		i.Params["VERSION"] = i.Version
	}
	for _, d := range i.Dependencies {
		if !monitor.ValidComposeProject(d.Project) || !monitor.ValidComposeDirectory(d.Directory) || !databaseName.MatchString(d.Database) || !databaseName.MatchString(d.User) {
			return nil, errors.New("invalid application database dependency")
		}
	}
	return json.MarshalIndent(i, "", "  ")
}

func ParseInstalled(data []byte) (Installed, error) {
	var i Installed
	if err := json.Unmarshal(data, &i); err != nil {
		return i, err
	}
	if _, err := i.Encode(); err != nil {
		return Installed{}, err
	}
	for _, key := range i.Secrets {
		delete(i.Params, key)
	}
	return i, nil
}

// Identify combines current container labels with durable project metadata.
func Identify(rows []monitor.Container, registered Installed) Installed {
	for _, row := range rows {
		id := row.Labels[LabelApp]
		if !idPattern.MatchString(id) || !monitor.ValidComposeProject(row.Project) {
			continue
		}
		if registered.ID != id || registered.Name != row.Project {
			registered = Installed{ID: id, Name: row.Project}
		}
		if version := row.Labels[LabelVersion]; tagPattern.MatchString(version) {
			registered.Version = version
		}
		if registered.Created.IsZero() {
			registered.Created = row.Created
		}
		break
	}
	return registered
}

func (i Installed) Ports(app *App) []int {
	var ports []int
	if app != nil {
		for _, p := range app.Params {
			if p.Type == ParamPort {
				if n, _ := strconv.Atoi(i.Params[p.Key]); n > 0 && n <= 65535 && !slices.Contains(ports, n) {
					ports = append(ports, n)
				}
			}
		}
	}
	return ports
}
