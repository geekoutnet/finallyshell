package pluginhost

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ReleaseURL is where the published plugins are: the assets of this
// repository's release tagged "plugins" (a full release, never the latest,
// so the app's updates and version numbers ignore it).
const ReleaseURL = "https://github.com/geekoutnet/finallyshell/releases/download/plugins/"

// The index's assets in the release.
const (
	IndexFile     = "index.json"
	SignatureFile = "index.json.sig"
)

// PublicKey checks the index's signature (Ed25519, base64). Its private
// half is tools/plugins/signing.key, kept in the repository by the owner's
// choice: the signature proves the index whole, not who made it.
const PublicKey = "xh+2q8iRJOTK6ZhdxAewd22arhMTVYX0NmwaVF+j0rI="

// Index lists the published plugins: index.json.
type Index struct {
	Plugins []IndexPlugin `json:"plugins"`
}

// IndexPlugin is a published plugin: what the store shows, and its
// versions, the newest last.
type IndexPlugin struct {
	ID          string         `json:"id"`
	Name        Text           `json:"name"`
	Description Text           `json:"description"`
	Icon        string         `json:"icon,omitempty"`
	Tint        string         `json:"tint,omitempty"`
	Versions    []IndexVersion `json:"versions"`
}

// IndexVersion is a published version of a plugin: its zip in the
// release, and what it needs and may do.
type IndexVersion struct {
	Version     string      `json:"version"`
	File        string      `json:"file"`
	SHA256      string      `json:"sha256"`
	Size        int64       `json:"size"`
	App         string      `json:"app,omitempty"`
	Permissions Permissions `json:"permissions"`
	Published   string      `json:"published,omitempty"`
}

// Latest is the newest version, nil for none.
func (p *IndexPlugin) Latest() *IndexVersion {
	if len(p.Versions) == 0 {
		return nil
	}
	return &p.Versions[len(p.Versions)-1]
}

// Plugin is the plugin id, nil for none.
func (x *Index) Plugin(id string) *IndexPlugin {
	for i := range x.Plugins {
		if x.Plugins[i].ID == id {
			return &x.Plugins[i]
		}
	}
	return nil
}

// ErrSignature is the error of an index whose signature does not check.
var ErrSignature = errors.New("plugin index: bad signature")

// ParseIndex checks the signature of data, index.json, against PublicKey
// and reads it.
func ParseIndex(data, signature []byte) (*Index, error) {
	return parseIndex(data, signature, PublicKey)
}

func parseIndex(data, signature []byte, publicKey string) (*Index, error) {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("plugin index: bad public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || !ed25519.Verify(key, data, sig) {
		return nil, ErrSignature
	}
	var x Index
	if err := json.Unmarshal(data, &x); err != nil {
		return nil, fmt.Errorf("plugin index: %w", err)
	}
	return &x, nil
}

// Sign signs data with the base64 Ed25519 seed (signing.key), for
// index.json.sig.
func Sign(data []byte, seed string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("plugin signing key: not a base64 Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(raw)
	if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != PublicKey {
		return nil, errors.New("plugin signing key: does not match PublicKey")
	}
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, data)) + "\n"), nil
}

// CheckSum says whether data is what v published.
func (v *IndexVersion) CheckSum(data []byte) error {
	sum := sha256.Sum256(data)
	if int64(len(data)) != v.Size || hex.EncodeToString(sum[:]) != strings.ToLower(v.SHA256) {
		return fmt.Errorf("plugin %s: the download does not match the index", v.File)
	}
	return nil
}

// CompareVersions compares versions as 1.2.3 (a leading v is ignored):
// -1, 0 or 1.
func CompareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := range 3 {
		switch {
		case pa[i] < pb[i]:
			return -1
		case pa[i] > pb[i]:
			return 1
		}
	}
	return 0
}

func versionParts(v string) [3]int {
	var parts [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "-")
	for i, s := range strings.SplitN(v, ".", 3) {
		parts[i], _ = strconv.Atoi(s)
	}
	return parts
}

// AppAllows says whether the app's version runs a plugin that needs min:
// a development build ("") runs every plugin.
func AppAllows(min, app string) bool {
	return min == "" || app == "" || CompareVersions(app, min) >= 0
}
