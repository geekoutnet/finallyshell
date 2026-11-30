// Package appstore is the App Store of the Docker tab: a catalog of
// applications built into the program, each a Compose file with the
// parameters an install form asks for. The catalog is our own; nothing
// in it comes from another panel's store.
//
// An application is a folder of catalog/: app.json (App), compose.yaml,
// optionally compose.gpu.yaml (added with -f when the GPU is used) and
// files/ (written next to compose.yaml on install). compose.yaml refers
// to parameters only as ${KEY}; their values go in the project's .env,
// so no value is ever pasted into YAML or a shell command.
package appstore

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/monitor"
)

//go:embed catalog
var catalogFS embed.FS

// Text is a text in each language, by locale ("en", "zh-Hans").
type Text map[string]string

// In is t in lang, else in English.
func (t Text) In(lang string) string {
	if v := t[lang]; v != "" {
		return v
	}
	return t["en"]
}

// Param types.
const (
	ParamString   = "string"
	ParamPassword = "password" // a random [A-Za-z0-9]{20} by default
	ParamPort     = "port"
	ParamInt      = "int"
	ParamBool     = "bool"
	ParamSelect   = "select"
	ParamPath     = "path" // an absolute path on the server
	ParamDomain   = "domain"
	ParamURL      = "url"
	ParamEmail    = "email"
)

var paramTypes = []string{ParamString, ParamPassword, ParamPort, ParamInt, ParamBool, ParamSelect, ParamPath, ParamDomain, ParamURL, ParamEmail}

// Param is a field of an application's install form.
type Param struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Default  any      `json:"default,omitempty"`
	Label    Text     `json:"label"`
	Help     Text     `json:"help,omitempty"`
	Warning  Text     `json:"warning,omitempty"`
	Options  []string `json:"options,omitempty"` // for select
	Pattern  string   `json:"pattern,omitempty"`
	Min      *int     `json:"min,omitempty"`
	Max      *int     `json:"max,omitempty"`
	Required bool     `json:"required,omitempty"`
	Advanced bool     `json:"advanced,omitempty"` // under "More settings"
}

// Version is a version an application installs, a tag of its images
// (${VERSION} in compose.yaml).
type Version struct {
	Tag     string `json:"tag"`
	Default bool   `json:"default,omitempty"`
	// Upgrade "manual": switching to or from this version needs a dump
	// and restore (a database's major version), so updating refuses it.
	Upgrade string `json:"upgrade,omitempty"`
}

// Icon is an application's tile: a Lucide icon on a color.
type Icon struct {
	Lucide string `json:"lucide"`
	Color  string `json:"color"` // #RRGGBB
}

// Web is the application's web page: the port parameter it is on.
type Web struct {
	Param     string `json:"param"`
	Path      string `json:"path,omitempty"`
	HTTPS     bool   `json:"https,omitempty"` // the container itself serves HTTPS
	WebSocket bool   `json:"websocket,omitempty"`
}

// Post is a command run in a service after install on demand, as the
// first password of an application.
type Post struct {
	Label   Text     `json:"label"`
	Service string   `json:"service"`
	Exec    []string `json:"exec"`
}

// Dump is how a database application's data is dumped logically.
type Dump struct {
	Service string   `json:"service"`
	Exec    []string `json:"exec"` // writes the dump to stdout
	Restore []string `json:"restore,omitempty"`
	Ext     string   `json:"ext"` // file extension: "sql", "archive"
}

// Uses is a database an application can use from another installed
// application instead of its own: Kind is that application's Provides.
type Uses struct {
	Kind string `json:"kind"` // "mysql", "postgres", "redis", "mongo"
	// Parameter keys of this application the chosen application fills.
	Host     string `json:"host,omitempty"`
	Port     string `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Database string `json:"database,omitempty"`
	// Services of compose.yaml dropped when another application is used.
	Drop []string `json:"drop,omitempty"`
}

// App is an application of the catalog (app.json).
type App struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Category      string            `json:"category"`
	Description   Text              `json:"description"`
	Homepage      string            `json:"homepage"`
	License       string            `json:"license"` // the deployed software's own
	Icon          Icon              `json:"icon"`
	Versions      []Version         `json:"versions"`
	MinMemoryMB   int               `json:"minMemoryMB,omitempty"`
	MultiInstance bool              `json:"multiInstance,omitempty"`
	GPU           bool              `json:"gpu,omitempty"`
	Ollama        bool              `json:"ollama,omitempty"`
	Web           *Web              `json:"web,omitempty"`
	Params        []Param           `json:"params"`
	Notes         []Text            `json:"notes,omitempty"`
	Secrets       []string          `json:"secrets,omitempty"` // parameter keys kept out of .finallyshell-app.json
	Post          []Post            `json:"post,omitempty"`
	Dump          *Dump             `json:"dump,omitempty"`
	Provides      string            `json:"provides,omitempty"` // "mysql", "postgres", ... for Uses
	Database      *Database         `json:"database,omitempty"`
	Uses          []Uses            `json:"uses,omitempty"`
	Chown         map[string]string `json:"chown,omitempty"` // dir relative to the project → "uid:gid"

	Compose    string            `json:"-"` // compose.yaml
	ComposeGPU string            `json:"-"` // compose.gpu.yaml, or ""
	Files      map[string][]byte `json:"-"` // files/, by path relative to files/
	Source     string            `json:"-"` // "" for the built-in catalog, else the imported source's name
}

// DefaultVersion is the version installed unless another is chosen.
func (app *App) DefaultVersion() string {
	for _, v := range app.Versions {
		if v.Default {
			return v.Tag
		}
	}
	return app.Versions[0].Tag
}

// Category is a group of the store.
type Category struct {
	Key   string `json:"key"`
	Name  Text   `json:"name"`
	Order int    `json:"order"`
}

// Catalog is the applications of the store and their categories.
type Catalog struct {
	Version    string     `json:"version"` // YYYY.MM.DD
	Categories []Category `json:"categories"`
	Apps       []*App     `json:"-"` // by ID
}

// App is the application id, or nil.
func (c *Catalog) App(id string) *App {
	i, ok := slices.BinarySearchFunc(c.Apps, id, func(a *App, id string) int { return strings.Compare(a.ID, id) })
	if !ok {
		return nil
	}
	return c.Apps[i]
}

// Common parameters every application gets without declaring them.
var CommonParams = []string{"APP_NAME", "VERSION", "BIND_IP", "CPUS", "MEM_LIMIT", "TZ", "APP_NETWORK"}

// AppNetwork is the network applications share, to reach each other by
// service name.
const AppNetwork = "finallyshell-apps"

// Label keys written on an application's containers.
const (
	LabelApp     = "com.finallyshell.app"
	LabelVersion = "com.finallyshell.app.version"
)

var (
	idPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	keyPattern   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	refPattern   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:[:?-][^}]*)?\}`)
	tagPattern   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	ownerPattern = regexp.MustCompile(`^[0-9]+:[0-9]+$`)
)

// Builtin is the catalog built into the program.
func Builtin() (*Catalog, error) { return Load(catalogFS, "catalog", "") }

// BuiltinInventory reports the version and size of the embedded catalog.
func BuiltinInventory() (version string, count int, err error) {
	info, err := builtinInventory()
	return info.version, info.count, err
}

type catalogInventory struct {
	version string
	count   int
}

var builtinInventory = sync.OnceValues(func() (catalogInventory, error) {
	index, err := readCatalogIndex(catalogFS, "catalog")
	if err != nil {
		return catalogInventory{}, err
	}
	entries, err := fs.ReadDir(catalogFS, "catalog")
	if err != nil {
		return catalogInventory{}, err
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			count++
		}
	}
	return catalogInventory{version: index.Version, count: count}, nil
})

func readCatalogIndex(fsys fs.FS, root string) (Catalog, error) {
	var catalog Catalog
	data, err := fs.ReadFile(fsys, path.Join(root, "index.json"))
	if err != nil {
		return catalog, err
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return catalog, fmt.Errorf("index.json: %w", err)
	}
	return catalog, nil
}

// Load reads and validates a catalog from root of fsys: index.json and
// one folder per application. source names an imported catalog.
func Load(fsys fs.FS, root, source string) (*Catalog, error) {
	catalog, err := readCatalogIndex(fsys, root)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		app, err := loadApp(fsys, path.Join(root, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		if app.ID != entry.Name() {
			return nil, fmt.Errorf("%s/app.json: id %q is not the folder's name", entry.Name(), app.ID)
		}
		app.Source = source
		catalog.Apps = append(catalog.Apps, app)
	}
	sort.Slice(catalog.Apps, func(i, j int) bool { return catalog.Apps[i].ID < catalog.Apps[j].ID })
	if err := catalog.Validate(); err != nil {
		return nil, err
	}
	return &catalog, nil
}

func loadApp(fsys fs.FS, dir string) (*App, error) {
	data, err := fs.ReadFile(fsys, path.Join(dir, "app.json"))
	if err != nil {
		return nil, err
	}
	var app App
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&app); err != nil {
		return nil, fmt.Errorf("app.json: %w", err)
	}
	compose, err := fs.ReadFile(fsys, path.Join(dir, "compose.yaml"))
	if err != nil {
		return nil, err
	}
	app.Compose = string(compose)
	if gpu, err := fs.ReadFile(fsys, path.Join(dir, "compose.gpu.yaml")); err == nil {
		app.ComposeGPU = string(gpu)
	}
	files := path.Join(dir, "files")
	if _, err := fs.Stat(fsys, files); err == nil {
		app.Files = map[string][]byte{}
		err := fs.WalkDir(fsys, files, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(fsys, name)
			app.Files[strings.TrimPrefix(name, files+"/")] = data
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return &app, nil
}

// Validate checks every application of c, naming the application and
// field of the first problem.
func (c *Catalog) Validate() error {
	categories := map[string]bool{}
	for _, category := range c.Categories {
		if !idPattern.MatchString(category.Key) || categories[category.Key] {
			return fmt.Errorf("index.json: invalid or repeated category %q", category.Key)
		}
		categories[category.Key] = true
	}
	if c.Version != "" {
		if _, err := time.Parse("2006.01.02", c.Version); err != nil {
			return fmt.Errorf("index.json: version must be YYYY.MM.DD")
		}
	}
	seen := map[string]bool{}
	for _, app := range c.Apps {
		if err := app.validate(categories); err != nil {
			return fmt.Errorf("%s: %w", app.ID, err)
		}
		if seen[app.ID] {
			return fmt.Errorf("%s: id used twice", app.ID)
		}
		seen[app.ID] = true
	}
	return nil
}

func (app *App) validate(categories map[string]bool) error {
	switch {
	case !idPattern.MatchString(app.ID):
		return fmt.Errorf("id %q: lower-case letters, digits and -", app.ID)
	case app.Name == "":
		return fmt.Errorf("name is empty")
	case !categories[app.Category]:
		return fmt.Errorf("category %q is not in index.json", app.Category)
	case app.Description["en"] == "" || app.Description["zh-Hans"] == "":
		return fmt.Errorf("description needs en and zh-Hans")
	case app.Homepage == "" || app.License == "":
		return fmt.Errorf("homepage and license are required")
	case app.Icon.Lucide == "" || !regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`).MatchString(app.Icon.Color):
		return fmt.Errorf("icon needs a lucide name and a #RRGGBB color")
	case len(app.Versions) == 0:
		return fmt.Errorf("versions is empty")
	}
	defined := map[string]*Param{}
	tags := map[string]bool{}
	for _, version := range app.Versions {
		if !tagPattern.MatchString(version.Tag) || tags[version.Tag] {
			return fmt.Errorf("versions: invalid or repeated tag %q", version.Tag)
		}
		tags[version.Tag] = true
	}
	for _, key := range CommonParams {
		defined[key] = nil
	}
	for i := range app.Params {
		p := &app.Params[i]
		if !keyPattern.MatchString(p.Key) {
			return fmt.Errorf("params[%d]: key %q must match %s", i, p.Key, keyPattern)
		}
		if _, ok := defined[p.Key]; ok {
			return fmt.Errorf("params[%d]: key %s is defined twice or is a common parameter", i, p.Key)
		}
		if !slices.Contains(paramTypes, p.Type) {
			return fmt.Errorf("params[%d] %s: type %q", i, p.Key, p.Type)
		}
		if p.Type == ParamSelect && len(p.Options) == 0 {
			return fmt.Errorf("params[%d] %s: select without options", i, p.Key)
		}
		if p.Label["en"] == "" || p.Label["zh-Hans"] == "" {
			return fmt.Errorf("params[%d] %s: label needs en and zh-Hans", i, p.Key)
		}
		if p.Pattern != "" {
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return fmt.Errorf("params[%d] %s: invalid pattern", i, p.Key)
			}
		}
		defined[p.Key] = p
	}
	used := map[string]bool{}
	for _, text := range []string{app.Compose, app.ComposeGPU} {
		for _, m := range refPattern.FindAllStringSubmatch(text, -1) {
			if _, ok := defined[m[1]]; !ok {
				return fmt.Errorf("compose refers to ${%s}, which is not a parameter", m[1])
			}
			used[m[1]] = true
		}
	}
	for _, p := range app.Params {
		if !used[p.Key] && !app.usesKey(p.Key) {
			return fmt.Errorf("parameter %s is not used in compose.yaml", p.Key)
		}
	}
	if app.Web != nil {
		if p := defined[app.Web.Param]; p == nil || p.Type != ParamPort {
			return fmt.Errorf("web.param %q is not a port parameter", app.Web.Param)
		}
	}
	for _, key := range app.Secrets {
		if defined[key] == nil {
			return fmt.Errorf("secrets: %s is not a parameter", key)
		}
	}
	for dir, owner := range app.Chown {
		if !ValidRelative(dir) || !ownerPattern.MatchString(owner) {
			return fmt.Errorf("chown: invalid directory or owner for %q", dir)
		}
	}
	for _, use := range app.Uses {
		for _, key := range []string{use.Host, use.Port, use.User, use.Password, use.Database} {
			if key != "" && defined[key] == nil {
				return fmt.Errorf("uses: %q is not a parameter", key)
			}
		}
		for _, service := range use.Drop {
			if !monitor.ValidName(service) {
				return fmt.Errorf("uses: invalid service %q", service)
			}
		}
	}
	if app.Database != nil {
		db := app.Database
		if !monitor.ValidName(db.Service) || db.Internal < 1 || db.Internal > 65535 || defined[db.Port] == nil || defined[db.Password] == nil {
			return fmt.Errorf("database: invalid service, port or password parameter")
		}
	}
	return nil
}

// usesKey reports whether key is filled by a Uses entry.
func (app *App) usesKey(key string) bool {
	for _, u := range app.Uses {
		if slices.Contains([]string{u.Host, u.Port, u.User, u.Password, u.Database}, key) {
			return true
		}
	}
	return false
}
