package monitor

import "slices"

// NginxLogDirective is an explicit access_log or error_log declaration.
// Target is its first argument as parsed, without path resolution or variable
// expansion. Line is one-based in File; Context is the enclosing block path
// (for example, "http/server/location"), or "main" at the top level.
type NginxLogDirective struct {
	Directive, Target, File, Context string
	Line                             int
}

func (config *nginxConfig) collectLogDirectives() {
	main := config.tree.Main
	active := map[string]bool{main: true}
	// nginx -T dumps files in first-seen order, but each Unix glob() sorts
	// its own matches. Use C-locale order here, leaving site expansion alone.
	files := slices.Clone(config.tree.Files)
	slices.Sort(files)
	// Log inventory visits more scopes than site discovery. Limit its work
	// separately so it cannot spend the existing parser's expansion budget.
	remaining := nginxMaxExpandSteps
	var visit func([]nginxNode, string, string, nginxLogScope, int, int)
	visit = func(nodes []nginxNode, file, context string, scope nginxLogScope, blockDepth, includeDepth int) {
		for _, node := range nodes {
			if remaining == 0 {
				return
			}
			remaining--
			name := node.words[0]
			switch {
			case !node.block && name == "include" && len(node.words) == 2:
				if includeDepth == nginxMaxIncludeDepth {
					continue
				}
				for child := range nginxMatchingIncludes(files, config.include(node.words[1])) {
					if remaining == 0 {
						return
					}
					if active[child] {
						continue
					}
					active[child] = true
					visit(config.files[child], child, context, scope, blockDepth, includeDepth+1)
					delete(active, child)
				}
			case node.block:
				if child := scope.child(name); child != 0 && blockDepth < nginxMaxBlockDepth {
					childContext := name
					if scope != nginxLogMain {
						childContext = context + "/" + name
					}
					visit(node.child, file, childContext, child, blockDepth+1, includeDepth)
				}
			case len(node.words) >= 2 && scope.allows(name):
				config.tree.LogDirectives = append(config.tree.LogDirectives, NginxLogDirective{
					Directive: name, Target: node.words[1], File: file, Context: context, Line: node.line,
				})
			}
		}
	}
	visit(config.files[main], main, "main", nginxLogMain, 0, 0)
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
