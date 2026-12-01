// Command plugins packs and publishes the plugins in plugins/.
//
//	go run ./tools/plugins status                each plugin's version here and published
//	go run ./tools/plugins bump <id> [patch|minor|major|1.2.3]  raise the version in its plugin.json
//	go run ./tools/plugins pack <id>             zip plugins/<id> into dist/plugins
//	go run ./tools/plugins publish <id>          add it to the index and upload both to the release
//	go run ./tools/plugins publish -dry-run <id> write what it would upload into dist/plugins
//
// Plugins are published as the assets of this repository's release
// tagged "plugins", a full release that is never the latest one, so the
// app's updates and install-mac.sh (which read the latest release) and
// the release version numbers ignore it. Each version is a
// zip of its own (<id>-<version>.zip); index.json lists them all, signed
// into index.json.sig with signing.key, whose public half is
// pluginhost.PublicKey. A version is published once: change the version
// in plugin.json to publish again. Run it from the repository's root,
// with gh signed in.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/pluginhost"
)

const (
	repo = "geekoutnet/finallyshell"
	tag  = "plugins"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "status":
		err = status()
	case "bump":
		if len(os.Args) < 3 || len(os.Args) > 4 {
			usage()
		}
		how := "patch"
		if len(os.Args) == 4 {
			how = os.Args[3]
		}
		err = bump(os.Args[2], how)
	case "pack":
		fs := flag.NewFlagSet("pack", flag.ExitOnError)
		fs.Parse(os.Args[2:])
		if fs.NArg() != 1 {
			usage()
		}
		err = pack(fs.Arg(0))
	case "publish":
		fs := flag.NewFlagSet("publish", flag.ExitOnError)
		dry := fs.Bool("dry-run", false, "write the assets into dist/plugins, upload nothing")
		fs.Parse(os.Args[2:])
		if fs.NArg() != 1 {
			usage()
		}
		err = publish(fs.Arg(0), *dry)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "plugins:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: go run ./tools/plugins status | bump <id> [patch|minor|major|1.2.3] | pack <id> | publish [-dry-run] <id>")
	os.Exit(2)
}

const out = "dist/plugins"

func pack(id string) error {
	p, data, err := load(id)
	if err != nil {
		return err
	}
	name := filepath.Join(out, fileName(p))
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	fmt.Println(name)
	return os.WriteFile(name, data, 0o644)
}

func fileName(p *pluginhost.Plugin) string { return p.ID + "-" + p.Version + ".zip" }

func load(id string) (*pluginhost.Plugin, []byte, error) {
	dir := filepath.Join("plugins", id)
	p, err := pluginhost.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	if p.ID != id {
		return nil, nil, fmt.Errorf("plugins/%s holds plugin %s", id, p.ID)
	}
	data, err := pluginhost.Pack(dir)
	return p, data, err
}

// addVersion adds p's zip to the index, refusing a version published
// before, and keeps p's name, description and icon as the store's.
func addVersion(x *pluginhost.Index, p *pluginhost.Plugin, zip []byte, now time.Time) error {
	sum := sha256.Sum256(zip)
	v := pluginhost.IndexVersion{
		Version: p.Version, File: fileName(p), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(zip)),
		App: p.App, Permissions: p.Permissions, Published: now.UTC().Format(time.RFC3339),
	}
	entry := x.Plugin(p.ID)
	if entry == nil {
		x.Plugins = append(x.Plugins, pluginhost.IndexPlugin{ID: p.ID})
		entry = &x.Plugins[len(x.Plugins)-1]
	}
	for _, old := range entry.Versions {
		if old.Version == p.Version {
			return fmt.Errorf("%s %s is published already: raise the version in plugin.json", p.ID, p.Version)
		}
		if pluginhost.CompareVersions(old.Version, p.Version) > 0 {
			return fmt.Errorf("%s %s is older than the published %s", p.ID, p.Version, old.Version)
		}
	}
	entry.Name, entry.Description, entry.Icon, entry.Tint = p.Name, p.Description, p.Icon, p.Tint
	entry.Versions = append(entry.Versions, v)
	return nil
}

func gh(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %v: %v: %s", args, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return data, nil
}

// currentIndex is the published index, checked; empty when the release
// has none yet. exists says whether the release exists.
func currentIndex() (x *pluginhost.Index, exists bool, err error) {
	if _, err := gh("release", "view", tag, "-R", repo, "--json", "tagName"); err != nil {
		return &pluginhost.Index{}, false, nil
	}
	dir, err := os.MkdirTemp("", "plugins-index-")
	if err != nil {
		return nil, true, err
	}
	defer os.RemoveAll(dir)
	if _, err := gh("release", "download", tag, "-R", repo, "-D", dir, "-p", pluginhost.IndexFile, "-p", pluginhost.SignatureFile); err != nil {
		return &pluginhost.Index{}, true, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, pluginhost.IndexFile))
	if err != nil {
		return nil, true, err
	}
	sig, err := os.ReadFile(filepath.Join(dir, pluginhost.SignatureFile))
	if err != nil {
		return nil, true, err
	}
	x, err = pluginhost.ParseIndex(data, sig)
	return x, true, err
}

func publish(id string, dry bool) error {
	if !dry {
		changed, err := exec.Command("git", "status", "--porcelain", "--", filepath.Join("plugins", id)).Output()
		if err != nil {
			return fmt.Errorf("git status: %w", err)
		}
		if len(bytes.TrimSpace(changed)) > 0 {
			return fmt.Errorf("plugins/%s has uncommitted changes: commit them first, so the release matches the repository", id)
		}
	}
	p, zip, err := load(id)
	if err != nil {
		return err
	}
	key, err := os.ReadFile(filepath.Join("tools", "plugins", "signing.key"))
	if err != nil {
		return err
	}
	x, exists, err := currentIndex()
	if err != nil {
		return fmt.Errorf("the published index: %w", err)
	}
	if err := addVersion(x, p, zip, time.Now()); err != nil {
		return err
	}
	index, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		return err
	}
	sig, err := pluginhost.Sign(index, string(key))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	files := []string{filepath.Join(out, fileName(p)), filepath.Join(out, pluginhost.IndexFile), filepath.Join(out, pluginhost.SignatureFile)}
	for i, data := range [][]byte{zip, index, sig} {
		if err := os.WriteFile(files[i], data, 0o644); err != nil {
			return err
		}
	}
	if dry {
		fmt.Println("dry run: wrote", files)
		return nil
	}
	if !exists {
		notes := "Plugins of the app, installed from its Plugin Center. Not an app release."
		if _, err := gh("release", "create", tag, "-R", repo, "--latest=false", "--title", "Plugins", "--notes", notes, "--target", "dev"); err != nil {
			return err
		}
	}
	// The zip goes first: the index never names a file the release lacks.
	if _, err := gh("release", "upload", tag, "-R", repo, files[0]); err != nil {
		return err
	}
	if _, err := gh("release", "upload", tag, "-R", repo, "--clobber", files[1], files[2]); err != nil {
		return err
	}
	fmt.Printf("published %s %s\n", p.ID, p.Version)
	return nil
}

var versionField = regexp.MustCompile(`("version"\s*:\s*")(\d+\.\d+\.\d+)(")`)

// nextVersion is version raised by how: patch, minor, major, or a version.
func nextVersion(version, how string) (string, error) {
	parts := strings.Split(version, ".")
	n := make([]int, 3)
	for i := range n {
		n[i], _ = strconv.Atoi(parts[i])
	}
	switch how {
	case "patch":
		n[2]++
	case "minor":
		n[1], n[2] = n[1]+1, 0
	case "major":
		n[0], n[1], n[2] = n[0]+1, 0, 0
	default:
		if pluginhost.CompareVersions(how, version) <= 0 || len(strings.Split(how, ".")) != 3 {
			return "", fmt.Errorf("%q is not patch, minor, major or a version newer than %s", how, version)
		}
		return strings.TrimPrefix(how, "v"), nil
	}
	return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]), nil
}

// bump raises the version in plugins/<id>/plugin.json, keeping the rest of
// the file as it is.
func bump(id, how string) error {
	p, _, err := load(id)
	if err != nil {
		return err
	}
	next, err := nextVersion(p.Version, how)
	if err != nil {
		return err
	}
	name := filepath.Join("plugins", id, "plugin.json")
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	loc := versionField.FindSubmatchIndex(data)
	if loc == nil {
		return fmt.Errorf("%s: no version field", name)
	}
	data = append(append(append([]byte{}, data[:loc[4]]...), next...), data[loc[5]:]...)
	if err := os.WriteFile(name, data, 0o644); err != nil {
		return err
	}
	if _, _, err := load(id); err != nil {
		return err
	}
	fmt.Printf("%s %s -> %s\n", id, p.Version, next)
	return nil
}

// status prints each plugin's version here and published.
func status() error {
	x, _, err := currentIndex()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir("plugins")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p, err := pluginhost.Load(filepath.Join("plugins", e.Name()))
		if err != nil {
			fmt.Printf("%-20s broken: %v\n", e.Name(), err)
			continue
		}
		published, note := "-", "not published"
		if entry := x.Plugin(p.ID); entry != nil && entry.Latest() != nil {
			published = entry.Latest().Version
			switch c := pluginhost.CompareVersions(p.Version, published); {
			case c > 0:
				note = "ready to publish"
			case c == 0:
				note = "published (bump to publish changes)"
			default:
				note = "older than published"
			}
		}
		fmt.Printf("%-20s here %-10s published %-10s %s\n", p.ID, p.Version, published, note)
	}
	return nil
}
