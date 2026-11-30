package monitor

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
	// Log inventory visits more scopes than site discovery. Limit its work
	// separately so it cannot spend the existing parser's expansion budget.
	remaining := nginxMaxExpandSteps
	var visit func([]nginxNode, string, string, int, int)
	visit = func(nodes []nginxNode, file, context string, blockDepth, includeDepth int) {
		for _, node := range nodes {
			if remaining == 0 {
				return
			}
			remaining--
			name := node.words[0]
			switch {
			case name == "include" && len(node.words) == 2:
				if includeDepth == nginxMaxIncludeDepth {
					continue
				}
				for child := range config.matchingIncludes(config.include(node.words[1])) {
					if remaining == 0 {
						return
					}
					if active[child] {
						continue
					}
					active[child] = true
					visit(config.files[child], child, context, blockDepth, includeDepth+1)
					delete(active, child)
				}
			case node.block:
				if blockDepth < nginxMaxBlockDepth {
					visit(node.child, file, nginxLogContext(context, name), blockDepth+1, includeDepth)
				}
			case (name == "access_log" || name == "error_log") && len(node.words) >= 2:
				config.tree.LogDirectives = append(config.tree.LogDirectives, NginxLogDirective{
					Directive: name, Target: node.words[1], File: file, Context: context, Line: node.line,
				})
			}
		}
	}
	visit(config.files[main], main, "main", 0, 0)
}

func nginxLogContext(parent, block string) string {
	switch block {
	case "http", "stream", "mail", "server", "location", "if", "limit_except", "upstream", "events":
	default:
		// Keep context strings bounded even for unsupported module blocks.
		block = "other"
	}
	if parent == "main" {
		return block
	}
	return parent + "/" + block
}
