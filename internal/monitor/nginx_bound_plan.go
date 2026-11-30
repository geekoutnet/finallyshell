package monitor

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
)

var (
	errNginxBoundEvidence = errors.New("nginx bound evidence is incomplete or mismatched")
	errNginxBoundConflict = errors.New("nginx bound configuration has changed")
	errNginxBoundNoChange = errors.New("nginx bound configuration is unchanged")
)

type nginxBoundDigest [sha256.Size]byte

type nginxBoundOpID [16]byte

type nginxBoundDomain struct {
	endpoint, hostKey, scope string
}

// 认证端点是执行证据的一部分，不能作为可通过别名绕过的锁键。
type nginxBoundManagementScope struct {
	hostKey, scope string
}

func (d nginxBoundDomain) managementScope() nginxBoundManagementScope {
	return nginxBoundManagementScope{d.hostKey, d.scope}
}

type nginxBoundFileID struct {
	device, inode uint64
}

type nginxBoundInstance struct {
	domain                                   nginxBoundDomain
	boot, pidNamespace, mountNamespace       string
	pid                                      int
	startTicks                               uint64
	root, cwd, executable, main, prefix, log string
	rootID, cwdID, executableID              nginxBoundFileID
	credentials, executionContext            nginxBoundDigest
}

type nginxBoundFile struct {
	path    string
	id      nginxBoundFileID
	digest  nginxBoundDigest
	size    int64
	links   uint64
	regular bool
	owned   bool
}

type nginxBoundInclude struct {
	from, expression, match, resolved string
}

type nginxBoundEvidence struct {
	startup, live nginxBoundInstance
	// A verified historical witness alone is not a complete launch context.
	trustedLaunch, supportedNamespace, selfManaged, complete bool
	files                                                    []nginxBoundFile
	includes                                                 []nginxBoundInclude
}

type nginxBoundSnapshot struct {
	instance nginxBoundInstance
	files    []nginxBoundFile
	includes []nginxBoundInclude
}

type nginxBoundKey struct {
	id, parent                    nginxBoundOpID
	instance                      nginxBoundInstance
	original                      nginxBoundFile
	version, surrounding, desired nginxBoundDigest
	desiredSize                   int64
}

type nginxBoundPlan struct {
	key       nginxBoundKey
	candidate string
}

func (id nginxBoundFileID) valid() bool { return id.inode != 0 }

func (i nginxBoundInstance) valid() bool {
	return i.storageInstance().Valid()
}

// 只接受可信收集边界交付的完整证据。这里不从历史见证、路径或 NginxTree 签发。
func verifyNginxBoundSnapshot(e nginxBoundEvidence) (nginxBoundSnapshot, error) {
	if !e.trustedLaunch || !e.supportedNamespace || !e.selfManaged || !e.complete || e.startup != e.live || !e.live.valid() ||
		len(e.files) > 4096 || len(e.includes) > 16384 {
		return nginxBoundSnapshot{}, errNginxBoundEvidence
	}
	files := make(map[string]bool, len(e.files))
	for _, f := range e.files {
		if !ValidNginxPath(f.path) || !f.id.valid() || f.links == 0 || f.size < 0 || f.digest == (nginxBoundDigest{}) || files[f.path] {
			return nginxBoundSnapshot{}, errNginxBoundEvidence
		}
		files[f.path] = true
	}
	if !files[e.live.main] {
		return nginxBoundSnapshot{}, errNginxBoundEvidence
	}
	graph := make(map[string][]string)
	for _, edge := range e.includes {
		if !files[edge.from] || edge.expression == "" || len(edge.expression) > 1024 || strings.ContainsRune(edge.expression, 0) {
			return nginxBoundSnapshot{}, errNginxBoundEvidence
		}
		if edge.match == "" && edge.resolved == "" {
			continue // 保留无匹配的通配项，不能把它与无 include 混为一谈。
		}
		if !ValidNginxPath(edge.match) || !files[edge.resolved] {
			return nginxBoundSnapshot{}, errNginxBoundEvidence
		}
		graph[edge.from] = append(graph[edge.from], edge.resolved)
	}
	seen := make(map[string]bool, len(files))
	var visit func(string) bool
	visit = func(p string) bool {
		if complete, visited := seen[p]; visited {
			return complete
		}
		seen[p] = false
		for _, next := range graph[p] {
			if !visit(next) {
				return false
			}
		}
		seen[p] = true
		return true
	}
	if !visit(e.live.main) || len(seen) != len(files) {
		return nginxBoundSnapshot{}, errNginxBoundEvidence
	}
	ordered := slices.Clone(e.files)
	slices.SortFunc(ordered, func(a, b nginxBoundFile) int { return strings.Compare(a.path, b.path) })
	return nginxBoundSnapshot{e.live, ordered, slices.Clone(e.includes)}, nil
}

func (s nginxBoundSnapshot) editable(file string) (nginxBoundFile, bool) {
	if s.instance == (nginxBoundInstance{}) || !ValidNginxPath(file) || file == s.instance.main {
		return nginxBoundFile{}, false
	}
	var target nginxBoundFile
	for _, f := range s.files {
		if f.path == file {
			target = f
			break
		}
	}
	if !target.regular || !target.owned || target.links != 1 || target.size > SystemEditLimit || !target.id.valid() {
		return nginxBoundFile{}, false
	}
	for _, f := range s.files {
		if f.path != file && f.id == target.id {
			return nginxBoundFile{}, false
		}
	}
	refs := 0
	for _, e := range s.includes {
		if e.from == file || (e.match == file && e.resolved != file) {
			return nginxBoundFile{}, false
		}
		if e.resolved == file {
			if e.match != file {
				return nginxBoundFile{}, false
			}
			refs++
		}
	}
	return target, refs == 1
}

// 只编辑无 include 的叶子。按 Nginx 的引号、注释和词边界识别指令；
// 加一个无语义的分隔符，使末尾尚未加分号的 include 也能被识别。
func nginxBoundCandidateSafe(text string) bool {
	if !NginxConfigSafe(text) {
		return false
	}
	tokens, err := nginxTokens(text + "\n")
	if err != nil {
		return false
	}
	atHead := true
	for _, token := range tokens {
		if token.mark != 0 {
			atHead = true
			continue
		}
		if atHead && token.word == "include" {
			return false
		}
		atHead = false
	}
	return true
}

func newNginxBoundPlan(s nginxBoundSnapshot, file string, candidate []byte) (nginxBoundPlan, error) {
	original, ok := s.editable(file)
	text := string(candidate)
	if !ok || !nginxBoundCandidateSafe(text) {
		return nginxBoundPlan{}, errNginxBoundEvidence
	}
	desired := sha256.Sum256([]byte(text))
	if desired == original.digest {
		return nginxBoundPlan{}, errNginxBoundNoChange
	}
	var id nginxBoundOpID
	if _, err := rand.Read(id[:]); err != nil || id == (nginxBoundOpID{}) {
		return nginxBoundPlan{}, errNginxBoundEvidence
	}
	version, surrounding := s.versions(file)
	return nginxBoundPlan{nginxBoundKey{id: id, instance: s.instance, original: original,
		version: version, surrounding: surrounding, desired: desired, desiredSize: int64(len(text))}, text}, nil
}

// 文件按规范路径排序；包含条目保持收集方提供的语义顺序和重复项。
// 围绕目标的摘要屏蔽目标元数据，用来复核替换后的完整版本。
func (s nginxBoundSnapshot) versions(file string) (nginxBoundDigest, nginxBoundDigest) {
	version := func(excludeTarget bool) (out nginxBoundDigest) {
		h := sha256.New()
		var length [8]byte
		number := func(n uint64) {
			binary.BigEndian.PutUint64(length[:], n)
			h.Write(length[:])
		}
		text := func(v string) {
			number(uint64(len(v)))
			h.Write([]byte(v))
		}
		flag := func(v bool) {
			if v {
				number(1)
			} else {
				number(0)
			}
		}
		text("nginx-bound-config-v1")
		text(s.instance.main)
		number(uint64(len(s.files)))
		for _, f := range s.files {
			text(f.path)
			excluded := excludeTarget && f.path == file
			flag(excluded)
			if !excluded {
				number(f.id.device)
				number(f.id.inode)
				h.Write(f.digest[:])
				number(uint64(f.size))
				number(f.links)
				flag(f.regular)
				flag(f.owned)
			}
		}
		number(uint64(len(s.includes)))
		for _, e := range s.includes {
			text(e.from)
			text(e.expression)
			text(e.match)
			text(e.resolved)
		}
		h.Sum(out[:0])
		return out
	}
	return version(false), version(true)
}
