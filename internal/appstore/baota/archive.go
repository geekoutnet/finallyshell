package baota

import (
	"slices"
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

const (
	MaxArchiveBytes    = 32 << 20
	MaxArchiveEntries  = 512
	MaxFileBytes       = 4 << 20
	MaxUncompressedZIP = 32 << 20
	MaxZIPPathBytes    = 255
	maxComposeBytes    = 256 << 10
	maxComposeDepth    = 64
	maxComposeTokens   = 16_384
)

const composeFile = "docker-compose.yml"

// Archive provides read-only access to regular ZIP members in one selected root.
type Archive struct {
	files map[string]*zip.File
}

// OpenArchive indexes a caller-provided, fixed ZIP snapshot. Its size and
// backing bytes must stay unchanged and readable until all Archive reads end.
// Pass "." for the archive root or a relative directory, for example the root
// of the ordinary or GPU variant.
// The limits and path rules apply to the entire ZIP, including other roots.
// A missing root or Compose file returns an error matching fs.ErrNotExist.
func OpenArchive(input io.ReaderAt, size int64, root string) (*Archive, error) {
	if root != "." && !validZIPPath(root) {
		return nil, fmt.Errorf("ZIP root %q: %w", root, ErrInvalid)
	}
	if size > MaxArchiveBytes {
		return nil, fmt.Errorf("ZIP size: %w", ErrLimit)
	}
	if input == nil || size <= 0 {
		return nil, fmt.Errorf("ZIP input: %w", ErrInvalid)
	}
	z, err := zip.NewReader(input, size)
	if err != nil {
		return nil, archiveReadError("ZIP", err)
	}
	if len(z.File) > MaxArchiveEntries {
		return nil, fmt.Errorf("ZIP entry count: %w", ErrLimit)
	}
	files := make(map[string]*zip.File, len(z.File))
	seen := make(map[string]bool, len(z.File))
	composePath := path.Join(root, composeFile)
	var total uint64
	for _, member := range z.File {
		name, directory, err := zipMember(member)
		if err != nil {
			return nil, err
		}
		if err := addUnique(seen, name); err != nil {
			return nil, err
		}
		if directory && name == composePath {
			return nil, fmt.Errorf("ZIP member %q must be a regular file: %w", name, ErrInvalid)
		}
		if !directory {
			total += member.UncompressedSize64
			if total > MaxUncompressedZIP {
				return nil, fmt.Errorf("ZIP uncompressed size: %w", ErrLimit)
			}
			files[name] = member
		}
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if files[parent] != nil {
				return nil, fmt.Errorf("ZIP member %q has a regular file as its parent: %w", name, ErrInvalid)
			}
		}
	}
	if files[composePath] == nil {
		return nil, fmt.Errorf("ZIP member %q: %w", composePath, fs.ErrNotExist)
	}
	if root == "." {
		return &Archive{files: files}, nil
	}
	selected := make(map[string]*zip.File)
	for name, file := range files {
		if relative, ok := strings.CutPrefix(name, root+"/"); ok {
			selected[relative] = file
		}
	}
	return &Archive{files: selected}, nil
}

func zipMember(file *zip.File) (name string, directory bool, err error) {
	name, directory = strings.CutSuffix(file.Name, "/")
	if !validZIPPath(name) || file.NonUTF8 || file.Flags&1 != 0 || (file.Method != zip.Store && file.Method != zip.Deflate) {
		return "", false, fmt.Errorf("unsupported ZIP member %q: %w", file.Name, ErrInvalid)
	}
	mode := file.Mode().Type()
	if directory {
		if mode != fs.ModeDir || file.UncompressedSize64 != 0 {
			return "", false, fmt.Errorf("invalid ZIP directory %q: %w", file.Name, ErrInvalid)
		}
		return name, true, nil
	}
	if mode != 0 {
		return "", false, fmt.Errorf("non-regular ZIP member %q: %w", name, ErrInvalid)
	}
	if file.UncompressedSize64 > MaxFileBytes {
		return "", false, fmt.Errorf("ZIP member %q: %w", name, ErrLimit)
	}
	return name, false, nil
}

func validZIPPath(name string) bool {
	if name == "." || len(name) > MaxZIPPathBytes || !fs.ValidPath(name) || strings.ContainsAny(name, `\:<>"|?*`) {
		return false
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

// Names lists the regular members relative to the selected root, sorted.
func (a *Archive) Names() []string {
	names := make([]string, 0, len(a.files))
	for name := range a.files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// ReadFile reads a regular member relative to the selected root into a fresh
// byte slice. Missing members match fs.ErrNotExist. Compose receives basic
// YAML structure validation for inspection only. .env is UTF-8 text and is
// returned verbatim.
func (a *Archive) ReadFile(name string) ([]byte, error) {
	if !validZIPPath(name) {
		return nil, fmt.Errorf("ZIP member %q: %w", name, ErrInvalid)
	}
	file := a.files[name]
	if file == nil {
		return nil, fmt.Errorf("ZIP member %q: %w", name, fs.ErrNotExist)
	}
	limit := int64(MaxFileBytes)
	if name == composeFile {
		limit = maxComposeBytes
	}
	if file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("ZIP member %q: %w", name, ErrLimit)
	}
	reader, err := file.Open()
	if err != nil {
		return nil, archiveReadError(fmt.Sprintf("ZIP member %q", name), err)
	}
	defer reader.Close()
	data, err := readBounded(reader, limit)
	if err != nil {
		return nil, archiveReadError(fmt.Sprintf("ZIP member %q", name), err)
	}
	if (name == composeFile || name == ".env") && (!utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0) {
		return nil, fmt.Errorf("ZIP member %q must be UTF-8 text: %w", name, ErrInvalid)
	}
	if name == composeFile {
		if err := validateCompose(data); err != nil {
			return nil, fmt.Errorf("ZIP member %q: %w", name, err)
		}
	}
	return data, nil
}

func archiveReadError(context string, err error) error {
	// Reserve fs.ErrNotExist for a missing root or member in the ZIP index.
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w (%v)", context, ErrInvalid, err)
	}
	return fmt.Errorf("%s: %w (%w)", context, ErrInvalid, err)
}

func validateCompose(data []byte) error {
	// Inspect syntax without resolving aliases, loading external YAML references,
	// or interpreting Compose directives.
	tokens := lexer.Tokenize(string(data))
	if len(tokens) > maxComposeTokens || !boundedComposeDepth(tokens) {
		return ErrLimit
	}
	file, err := parser.Parse(tokens, 0)
	invalid := fmt.Errorf("expected one YAML document with a services mapping: %w", ErrInvalid)
	if err != nil || len(file.Docs) != 1 {
		return invalid
	}
	mapping, ok := file.Docs[0].Body.(*ast.MappingNode)
	if !ok {
		return invalid
	}
	for _, entry := range mapping.Values {
		if key, ok := entry.Key.(*ast.StringNode); ok && key.Value == "services" {
			services, ok := entry.Value.(*ast.MappingNode)
			if ok && validServices(services) {
				return nil
			}
			break
		}
	}
	return invalid
}

func boundedComposeDepth(tokens token.Tokens) bool {
	flow := 0
	for _, item := range tokens {
		switch item.Type {
		case token.MappingStartType, token.SequenceStartType:
			flow++
		case token.MappingEndType, token.SequenceEndType:
			if flow > 0 {
				flow--
			}
		}
		if flow+item.Position.IndentLevel > maxComposeDepth {
			return false
		}
	}
	return true
}

func validServices(services *ast.MappingNode) bool {
	for _, service := range services.Values {
		if _, ok := service.Key.(*ast.StringNode); !ok {
			return false
		}
		value := service.Value
		if anchor, ok := value.(*ast.AnchorNode); ok {
			value = anchor.Value
		}
		switch value.(type) {
		case *ast.MappingNode, *ast.AliasNode:
		default:
			return false
		}
	}
	return len(services.Values) > 0
}
