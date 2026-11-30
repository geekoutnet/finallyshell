package monitor

import (
	"path"
	"slices"
	"strings"
)

// NginxLogDirective is an explicit access_log or error_log declaration.
// Target is its first argument as parsed, without path resolution or variable
// expansion. Line is one-based in File; Context is the enclosing block path
// (for example, "http/server/location"), or "main" at the top level.
type NginxLogDirective struct {
	Directive, Target, File, Context string
	Line                             int
}

func (config *nginxConfig) collectLogDirectives() {
	// nginx -T dumps files in first-seen order, but each Unix glob() sorts
	// its own matches. Use C-locale order here, leaving site expansion alone.
	files := slices.Clone(config.tree.Files)
	slices.Sort(files)
	walk := nginxLogWalk{
		config: config, files: files, active: map[string]bool{},
		unparsed: map[string]bool{}, remaining: nginxMaxExpandSteps,
	}
	for _, file := range config.tree.Unparsed {
		walk.unparsed[file] = true
	}
	walk.file(config.tree.Main, "main", nginxLogMain, 0, 0)
}

type nginxLogWalk struct {
	config           *nginxConfig
	files            []string
	active, unparsed map[string]bool
	remaining        int
}

// take charges one AST node, glob candidate, matching include edge, or file
// entry (even an empty file) against a budget separate from site parsing.
func (walk *nginxLogWalk) take() bool {
	if walk.remaining == 0 {
		walk.config.tree.LogDirectivesIncomplete = true
		return false
	}
	walk.remaining--
	return true
}

func (walk *nginxLogWalk) file(file, context string, scope nginxLogScope, blockDepth, includeDepth int) bool {
	nodes, found := walk.config.files[file]
	if !found || walk.unparsed[file] || walk.active[file] || (includeDepth > nginxMaxIncludeDepth && len(nodes) != 0) {
		walk.config.tree.LogDirectivesIncomplete = true
		return true
	}
	if !walk.take() {
		return false
	}
	walk.active[file] = true
	ok := walk.nodes(nodes, file, context, scope, blockDepth, includeDepth)
	delete(walk.active, file)
	return ok
}

func (walk *nginxLogWalk) include(raw string, visit func(string) bool) bool {
	// Cleaning can erase a glob component before "..". The dump cannot
	// tell us which directories that component would have matched.
	if strings.ContainsAny(raw, "*?[") && slices.Contains(strings.Split(raw, "/"), "..") {
		walk.config.tree.LogDirectivesIncomplete = true
		return true
	}
	pattern := walk.config.include(raw)
	if !strings.ContainsAny(pattern, "*?[") {
		return walk.take() && visit(pattern)
	}
	var parts []nginxLogGlobPart
	for part := range strings.SplitSeq(pattern, "/") {
		normalized, ok := parseNginxLogGlobPart(part)
		if !ok {
			walk.config.tree.LogDirectivesIncomplete = true
			return true
		}
		parts = append(parts, normalized)
	}
	for _, file := range walk.files {
		if !walk.take() {
			return false
		}
		match, uncertain := nginxLogGlobMatches(parts, file)
		if uncertain {
			walk.config.tree.LogDirectivesIncomplete = true
		}
		if match {
			if !walk.take() || !visit(file) {
				return false
			}
		}
	}
	return true
}

type nginxLogGlobPart struct {
	pattern    string
	singleChar bool
}

// parseNginxLogGlobPart translates Unix class negation for path.Match. Do not
// guess at named classes, equivalence classes, or collating symbols.
func parseNginxLogGlobPart(part string) (nginxLogGlobPart, bool) {
	var normalized strings.Builder
	start := 0
	inClass, singleChar := false, false
	for i := 0; i < len(part); i++ {
		switch part[i] {
		case '\\':
			i++ // An escaped bracket is literal.
		case '?':
			singleChar = true
		case '[':
			singleChar = true
			if i+1 == len(part) {
				continue // Let path.Match validate the class.
			}
			if inClass {
				switch part[i+1] {
				case ':', '=', '.':
					return nginxLogGlobPart{}, false
				}
				continue
			}
			inClass = true
			switch part[i+1] {
			case '^':
				// POSIX leaves a native leading caret unspecified.
				return nginxLogGlobPart{}, false
			case '!':
				normalized.WriteString(part[start : i+1])
				normalized.WriteByte('^')
				i++
				start = i + 1
			}
		case ']':
			inClass = false
		}
	}
	if start != 0 {
		normalized.WriteString(part[start:])
		part = normalized.String()
	}
	_, err := path.Match(part, "")
	return nginxLogGlobPart{pattern: part, singleChar: singleChar}, err == nil
}

func nginxLogGlobMatches(parts []nginxLogGlobPart, file string) (match, uncertain bool) {
	for i, part := range parts {
		segment, rest, more := strings.Cut(file, "/")
		if more != (i+1 < len(parts)) {
			return false, false
		}
		// A wildcard can only select a hidden name if the dot is explicit.
		if strings.HasPrefix(segment, ".") && !strings.HasPrefix(part.pattern, ".") && !strings.HasPrefix(part.pattern, `\.`) {
			return false, false
		}
		if part.singleChar && strings.IndexFunc(segment, func(r rune) bool { return r > '\x7f' }) >= 0 {
			// The dump does not say whether glob() compared bytes or characters.
			uncertain = true
		} else if matched, _ := path.Match(part.pattern, segment); !matched {
			return false, false
		}
		file = rest
	}
	return !uncertain, uncertain
}

func (walk *nginxLogWalk) nodes(nodes []nginxNode, file, context string, scope nginxLogScope, blockDepth, includeDepth int) bool {
	for _, node := range nodes {
		if !walk.take() {
			return false
		}
		name := node.words[0]
		switch {
		case !node.block && name == "include" && len(node.words) == 2:
			if !walk.include(node.words[1], func(child string) bool {
				return walk.file(child, context, scope, blockDepth, includeDepth+1)
			}) {
				return false
			}
		case node.block:
			child := scope.child(name)
			if child == 0 || len(node.child) == 0 {
				continue
			}
			if blockDepth == nginxMaxBlockDepth {
				walk.config.tree.LogDirectivesIncomplete = true
				continue
			}
			childContext := name
			if scope != nginxLogMain {
				childContext = context + "/" + name
			}
			if !walk.nodes(node.child, file, childContext, child, blockDepth+1, includeDepth) {
				return false
			}
		case len(node.words) >= 2 && scope.allows(name):
			walk.config.tree.LogDirectives = append(walk.config.tree.LogDirectives, NginxLogDirective{
				Directive: name, Target: node.words[1], File: file, Context: context, Line: node.line,
			})
		}
	}
	return true
}

type nginxLogScope uint8

const (
	nginxLogMain nginxLogScope = iota + 1
	nginxLogHTTP
	nginxLogHTTPServer
	nginxLogHTTPLocation
	nginxLogHTTPConditional
	nginxLogStream
	nginxLogStreamServer
	nginxLogMail
	nginxLogMailServer
)

// child enumerates configuration scopes whose syntax permits log declarations.
// Other blocks can have their own syntax, e.g. "access_log" as a map key.
func (scope nginxLogScope) child(block string) nginxLogScope {
	switch block {
	case "http":
		if scope == nginxLogMain {
			return nginxLogHTTP
		}
	case "stream":
		if scope == nginxLogMain {
			return nginxLogStream
		}
	case "mail":
		if scope == nginxLogMain {
			return nginxLogMail
		}
	case "server":
		switch scope {
		case nginxLogHTTP:
			return nginxLogHTTPServer
		case nginxLogStream:
			return nginxLogStreamServer
		case nginxLogMail:
			return nginxLogMailServer
		}
	case "location":
		if scope == nginxLogHTTPServer || scope == nginxLogHTTPLocation {
			return nginxLogHTTPLocation
		}
	case "if", "limit_except":
		if scope == nginxLogHTTPLocation {
			return nginxLogHTTPConditional
		}
	}
	return 0
}

func (scope nginxLogScope) allows(directive string) bool {
	switch directive {
	case "access_log":
		return scope != nginxLogMain && scope != nginxLogMail && scope != nginxLogMailServer
	case "error_log":
		return scope != nginxLogHTTPConditional
	default:
		return false
	}
}
