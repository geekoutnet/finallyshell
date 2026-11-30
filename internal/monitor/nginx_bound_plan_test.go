package monitor

import (
	"crypto/sha256"
	"errors"
	"testing"
)

const boundLeaf = "/nginx/conf/site.conf"

func boundDigest(s string) nginxBoundDigest { return sha256.Sum256([]byte(s)) }

func boundEvidence() nginxBoundEvidence {
	a := nginxBoundInstance{
		domain: nginxBoundDomain{"a.test:22", "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "nginx-control"},
		boot:   "boot-1", pidNamespace: "pidns-1", mountNamespace: "mntns-1", pid: 72, startTicks: 92,
		root: "/", cwd: "/nginx", executable: "/nginx/bin/nginx", main: "/nginx/nginx.conf", prefix: "/nginx", log: "/nginx/error.log",
		rootID: nginxBoundFileID{1, 1}, cwdID: nginxBoundFileID{1, 2}, executableID: nginxBoundFileID{1, 3},
		credentials: boundDigest("fixture uid/gid"), executionContext: boundDigest("trusted effective argv and execution context"),
	}
	return nginxBoundEvidence{
		startup: a, live: a, trustedLaunch: true, supportedNamespace: true, selfManaged: true, complete: true,
		files: []nginxBoundFile{
			{a.main, nginxBoundFileID{1, 4}, boundDigest("main"), 4, 1, true, false},
			{boundLeaf, nginxBoundFileID{1, 5}, boundDigest("old\r\n"), 5, 1, true, true},
			{"/nginx/conf/other.conf", nginxBoundFileID{1, 6}, boundDigest("other"), 5, 1, true, false},
		},
		includes: []nginxBoundInclude{
			{a.main, "conf/*.conf", boundLeaf, boundLeaf},
			{a.main, "conf/*.conf", "/nginx/conf/other.conf", "/nginx/conf/other.conf"},
			{a.main, "unmatched/*.conf", "", ""},
		},
	}
}

func boundSnapshot(t *testing.T, e nginxBoundEvidence) nginxBoundSnapshot {
	t.Helper()
	s, err := verifyNginxBoundSnapshot(e)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func boundPlan(t *testing.T, e nginxBoundEvidence) nginxBoundPlan {
	t.Helper()
	p, err := newNginxBoundPlan(boundSnapshot(t, e), boundLeaf, []byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNginxBoundPlanEvidence(t *testing.T) {
	t.Run("valid binding freezes original and candidate bytes", func(t *testing.T) {
		e := boundEvidence()
		s := boundSnapshot(t, e)
		e.files[1].id.inode++
		e.includes[0].resolved = ""
		text := []byte("old\n")
		p, err := newNginxBoundPlan(s, boundLeaf, text)
		if err != nil {
			t.Fatal(err)
		}
		text[0] = 'X'
		if p.candidate != "old\n" || p.key.desired != boundDigest("old\n") || p.key.original.id.inode != 5 || p.key.id == (nginxBoundOpID{}) {
			t.Fatal("plan did not freeze target identity and raw bytes")
		}
		if _, err := newNginxBoundPlan(s, boundLeaf, []byte("old\r\n")); !errors.Is(err, errNginxBoundNoChange) {
			t.Fatalf("identical bytes: %v", err)
		}
		for _, file := range []string{s.instance.main, "/nginx/conf/other.conf", "/nginx/conf/missing.conf"} {
			if _, err := newNginxBoundPlan(s, file, []byte("new")); !errors.Is(err, errNginxBoundEvidence) {
				t.Fatalf("unbound target %q accepted: %v", file, err)
			}
		}
	})
	for name, change := range map[string]func(*nginxBoundEvidence){
		"historical witness or rewritten argv only": func(e *nginxBoundEvidence) { e.trustedLaunch = false },
		"different actual execution context":        func(e *nginxBoundEvidence) { e.live.executionContext = boundDigest("current service declaration") },
		"different authenticated host":              func(e *nginxBoundEvidence) { e.live.domain.endpoint = "b.test:22" },
		"noncanonical management scope": func(e *nginxBoundEvidence) {
			e.live.domain.scope = "two names"
			e.startup = e.live
		},
		"unpersistable startup identity": func(e *nginxBoundEvidence) {
			e.live.mountNamespace = "mnt with spaces"
			e.startup = e.live
		},
		"same MainPID different generation": func(e *nginxBoundEvidence) { e.live.startTicks++ },
		"different mount namespace":         func(e *nginxBoundEvidence) { e.live.mountNamespace = "other" },
		"unsupported namespace":             func(e *nginxBoundEvidence) { e.supportedNamespace = false },
		"binary replaced on same path":      func(e *nginxBoundEvidence) { e.live.executableID.inode++ },
		"unknown or panel managed":          func(e *nginxBoundEvidence) { e.selfManaged = false },
		"incomplete graph":                  func(e *nginxBoundEvidence) { e.complete = false },
		"graph references missing config":   func(e *nginxBoundEvidence) { e.files = e.files[:2] },
		"target shared":                     func(e *nginxBoundEvidence) { e.files[1].owned = false },
		"target hard link":                  func(e *nginxBoundEvidence) { e.files[1].links = 2 },
		"nonregular target":                 func(e *nginxBoundEvidence) { e.files[1].regular = false },
		"target has a path alias":           func(e *nginxBoundEvidence) { e.includes[0].match = "/nginx/conf/link.conf" },
		"target is not a leaf": func(e *nginxBoundEvidence) {
			e.includes = append(e.includes, nginxBoundInclude{boundLeaf, "missing.conf", "", ""})
		},
		"target occurrence is ambiguous":   func(e *nginxBoundEvidence) { e.includes = append(e.includes, e.includes[0]) },
		"identity reused at a second path": func(e *nginxBoundEvidence) { e.files[2].id = e.files[1].id },
	} {
		t.Run(name, func(t *testing.T) {
			e := boundEvidence()
			change(&e)
			s, err := verifyNginxBoundSnapshot(e)
			if err == nil {
				_, err = newNginxBoundPlan(s, boundLeaf, []byte("new"))
			}
			if !errors.Is(err, errNginxBoundEvidence) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestNginxBoundPlanRejectsIncludeInCandidate(t *testing.T) {
	s := boundSnapshot(t, boundEvidence())
	for _, candidate := range []string{
		"include ignored/*.conf;\n",
		"location / { 'include' ignored/*.conf; }\n",
		"# a line\n\"include\" /nginx/conf/other.conf;\n",
	} {
		if _, err := newNginxBoundPlan(s, boundLeaf, []byte(candidate)); !errors.Is(err, errNginxBoundEvidence) {
			t.Errorf("candidate could change the include graph: %q: %v", candidate, err)
		}
	}
	if _, err := newNginxBoundPlan(s, boundLeaf, []byte("# include comment\nreturn 200 'include';\n")); err != nil {
		t.Fatalf("a comment or argument is not an include directive: %v", err)
	}
}

func TestNginxBoundPlanExternalEdit(t *testing.T) {
	e := boundEvidence()
	v, rest := boundSnapshot(t, e).versions(boundLeaf)
	for name, change := range map[string]struct {
		edit          func(*nginxBoundEvidence)
		changesOthers bool
	}{
		"target bytes": {func(e *nginxBoundEvidence) { e.files[1].digest = boundDigest("external") }, false},
		"target inode": {func(e *nginxBoundEvidence) { e.files[1].id.inode++ }, false},
		"other bytes":  {func(e *nginxBoundEvidence) { e.files[2].digest = boundDigest("external") }, true},
		"other alias":  {func(e *nginxBoundEvidence) { e.includes[1].match = "/nginx/conf/link.conf" }, true},
		"order":        {func(e *nginxBoundEvidence) { e.includes[1], e.includes[0] = e.includes[0], e.includes[1] }, true},
		"repeat":       {func(e *nginxBoundEvidence) { e.includes = append(e.includes, e.includes[1]) }, true},
		"empty glob":   {func(e *nginxBoundEvidence) { e.includes[2].expression = "different/*.conf" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			changed := boundEvidence()
			change.edit(&changed)
			got, remaining := boundSnapshot(t, changed).versions(boundLeaf)
			if got == v || (remaining != rest) != change.changesOthers {
				t.Fatal("ordered snapshot did not distinguish a disk change")
			}
		})
	}
}
