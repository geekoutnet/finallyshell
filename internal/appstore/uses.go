package appstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/monitor"

	"github.com/goccy/go-yaml"
)

// Database describes the administrator connection of a database template.
// Credential fields name values in the project's .env file.
type Database struct {
	Service  string `json:"service"`
	Port     string `json:"port"`
	Internal int    `json:"internal"`
	User     string `json:"user,omitempty"`
	Password string `json:"password"`
	Name     string `json:"name,omitempty"`
}

func (app *App) DatabaseInfo() *Database {
	if app.Database != nil {
		return app.Database
	}
	switch app.ID {
	case "mysql":
		return &Database{"mysql", "MYSQL_PORT", 3306, "", "MYSQL_ROOT_PASSWORD", ""}
	case "mariadb":
		return &Database{"mariadb", "MARIADB_PORT", 3306, "", "MARIADB_ROOT_PASSWORD", ""}
	case "postgres", "postgresql":
		return &Database{"postgres", "PG_PORT", 5432, "POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DB"}
	case "redis":
		return &Database{"redis", "REDIS_PORT", 6379, "", "REDIS_PASSWORD", ""}
	case "mongo", "mongodb":
		return &Database{"mongo", "MONGO_PORT", 27017, "MONGO_INITDB_ROOT_USERNAME", "MONGO_INITDB_ROOT_PASSWORD", ""}
	}
	return nil
}

func CompatibleDatabase(wanted, actual string) bool {
	return wanted != "" && (wanted == actual || wanted == "mysql" && actual == "mariadb")
}

func (app *App) DatabaseKind() string {
	if app.ID == "mariadb" && app.Provides == "mysql" {
		return "mariadb"
	}
	return app.Provides
}

type DatabaseTarget struct {
	Kind, Host, Project, AdminPassword string
	Port                               int
}

var databaseName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,29}$`)

func databaseValues(app *App, in Install) (map[string]string, error) {
	values := make(map[string]string, len(in.Values))
	maps.Copy(values, in.Values)
	for i, target := range in.Databases {
		if i < 0 || i >= len(app.Uses) || !monitor.ValidName(target.Host) || !monitor.ValidComposeProject(target.Project) || target.Port < 1 || target.Port > 65535 {
			return nil, FieldError{"DATABASE"}
		}
		use := app.Uses[i]
		if !CompatibleDatabase(use.Kind, target.Kind) {
			return nil, FieldError{"DATABASE"}
		}
		// A project owns a separate role and database even when templates share defaults.
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", in.Name, i)))
		name := fmt.Sprintf("fs_%x", hash[:10])
		for key, value := range map[string]string{use.Host: target.Host, use.Port: strconv.Itoa(target.Port), use.Database: name, use.User: name} {
			if key != "" {
				values[key] = value
			}
		}
		if use.Password != "" {
			if target.Kind == "redis" && target.AdminPassword != "" {
				values[use.Password] = target.AdminPassword
			} else if values[use.Password] == "" {
				values[use.Password] = RandomPassword(20)
			}
		}
	}
	return values, nil
}

func databasePort(app *App, in Install, key string) bool {
	for i := range in.Databases {
		if app.Uses[i].Port == key {
			return true
		}
	}
	return false
}

// prepareCompose changes only the document structure. Compose still expands
// all parameter references using .env after the document reaches the server.
func prepareCompose(app *App, text string, targets map[int]DatabaseTarget, override bool) (string, error) {
	if len(text) > 1<<20 || strings.ContainsRune(text, 0) {
		return "", FieldError{"COMPOSE"}
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return "", FieldError{"COMPOSE"}
	}
	services, ok := doc["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return "", FieldError{"COMPOSE"}
	}
	var removed []string
	for i := range targets {
		removed = append(removed, app.Uses[i].Drop...)
	}
	for _, service := range removed {
		delete(services, service)
	}
	if override && len(services) == 0 {
		return "services: {}\n", nil
	}
	for name, value := range services {
		service, ok := value.(map[string]any)
		if !ok || !monitor.ValidName(name) {
			return "", FieldError{"COMPOSE"}
		}
		switch deps := service["depends_on"].(type) {
		case []any:
			service["depends_on"] = slices.DeleteFunc(deps, func(v any) bool {
				key, _ := v.(string)
				return slices.Contains(removed, key)
			})
		case map[string]any:
			for _, dep := range removed {
				delete(deps, dep)
			}
		}
		labels := make(map[string]any)
		switch existing := service["labels"].(type) {
		case map[string]any:
			labels = existing
		case []any:
			for _, item := range existing {
				if str, ok := item.(string); ok {
					key, value, _ := strings.Cut(str, "=")
					labels[key] = value
				}
			}
		}
		labels[LabelApp], labels[LabelVersion] = app.ID, "${VERSION}"
		service["labels"] = labels
	}
	if len(services) == 0 {
		return "", FieldError{"COMPOSE"}
	}
	output, err := yaml.Marshal(doc)
	return string(output), err
}

// DatabaseSQL builds SQL for stdin. Identifiers are limited to portable
// database and user names. Administrative credentials are supplied separately.
func DatabaseSQL(kind, name, user, password string, drop bool) (string, error) {
	if !databaseName.MatchString(name) || !databaseName.MatchString(user) || (!drop && (password == "" || !validEnvValue(password) || strings.Contains(password, `\`))) {
		return "", errors.New("invalid database credentials")
	}
	switch kind {
	case "mysql", "mariadb":
		if drop {
			return fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;\nDROP USER IF EXISTS '%s'@'%%';\n", name, user), nil
		}
		return fmt.Sprintf("CREATE DATABASE `%s`;\nCREATE USER '%s'@'%%' IDENTIFIED BY '%s';\nGRANT ALL ON `%s`.* TO '%s'@'%%';\n", name, user, password, name, user), nil
	case "postgres":
		if drop {
			return fmt.Sprintf("DROP DATABASE IF EXISTS \"%s\";\nDROP ROLE IF EXISTS \"%s\";\n", name, user), nil
		}
		return fmt.Sprintf("CREATE ROLE \"%s\" LOGIN PASSWORD '%s';\nCREATE DATABASE \"%s\" OWNER \"%s\";\n", user, password, name, user), nil
	}
	return "", errors.New("database does not support provisioning a dedicated user")
}

func PasswordSQL(kind, user, password string) (string, error) {
	if !databaseName.MatchString(user) || password == "" || !validEnvValue(password) || strings.Contains(password, `\`) {
		return "", errors.New("invalid database credentials")
	}
	switch kind {
	case "mysql", "mariadb":
		return fmt.Sprintf("ALTER USER CURRENT_USER() IDENTIFIED BY '%s';\n", password), nil
	case "postgres":
		return fmt.Sprintf("ALTER ROLE \"%s\" PASSWORD '%s';\n", user, password), nil
	}
	return "", errors.New("unsupported database engine")
}
