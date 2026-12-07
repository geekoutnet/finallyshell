package app

// Languages MyGo's editor does not know, which servers are full of:
// PowerShell, batch files, Perl, Terraform, Groovy (Jenkinsfile), CMake
// and logs. Each is a wordLexer, a small lexer of comments, strings,
// variables and words, as good as a TextMate grammar's first pass.

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui/editor"
)

var (
	powershellCodeLanguage = &editor.Language{
		Name: "PowerShell", Extensions: []string{".ps1", ".psm1", ".psd1"}, LineComment: "#", BlockComment: [2]string{"<#", "#>"},
		WordChars: "-", Brackets: extraBrackets, AutoClose: extraAutoClose(`"'`), TabSize: 4,
		Tokenizer: &wordLexer{lineComments: []string{"#"}, block: [2]string{"<#", "#>"}, quotes: `"'`, rawQuotes: "'", escape: '`',
			multiline: true, interp: true, sigils: "$", wordChars: "-", fold: true, calls: true, verbNoun: true, operators: "+-*/%=!<>|&",
			words: words(editor.TokenKeyword, "begin break catch class continue data do dynamicparam else elseif end enum exit filter finally for foreach function if in param process return switch throw trap try until using while workflow -eq -ne -gt -ge -lt -le -like -notlike -match -notmatch -contains -notcontains -in -notin -and -or -not -xor -is -isnot -replace -f",
				editor.TokenConstant, "$true $false $null")},
	}
	batchCodeLanguage = &editor.Language{
		Name: "Batch", Extensions: []string{".bat", ".cmd"}, LineComment: "REM", TabSize: 4,
		Brackets: []editor.BracketPair{{Open: "(", Close: ")"}}, AutoClose: []editor.BracketPair{{Open: "(", Close: ")"}, {Open: `"`, Close: `"`, NotIn: notInCode}},
		Tokenizer: &wordLexer{startComments: []string{"rem", "::", "@rem"}, quotes: `"`, percentVars: true, fold: true, operators: "=<>|&",
			words: words(editor.TokenKeyword, "call cd chdir cls copy del dir echo else endlocal erase errorlevel exist exit for goto if in md mkdir move not pause popd pushd rd ren rename rmdir set setlocal shift start title type do defined equ neq lss leq gtr geq enabledelayedexpansion enableextensions")},
	}
	perlCodeLanguage = &editor.Language{
		Name: "Perl", Extensions: []string{".pl", ".pm", ".pod"}, LineComment: "#",
		Brackets: extraBrackets, AutoClose: extraAutoClose(`"'`), TabSize: 4,
		Tokenizer: &wordLexer{lineComments: []string{"#"}, quotes: "\"'`", rawQuotes: "'", escape: '\\', multiline: true, interp: true, sigils: "$@%", calls: true, operators: "+-*/%=!<>|&~?:.",
			words: words(editor.TokenKeyword, "my our local sub package use no require return if elsif else unless while until for foreach last next redo do eval die warn print printf say open close defined undef wantarray and or not eq ne lt gt le ge cmp x qw q qq m s tr y BEGIN END",
				editor.TokenConstant, "__FILE__ __LINE__ __PACKAGE__ __DATA__ __END__")},
	}
	hclCodeLanguage = &editor.Language{
		Name: "HCL / Terraform", Extensions: []string{".tf", ".tfvars", ".hcl", ".nomad"}, LineComment: "#", BlockComment: [2]string{"/*", "*/"},
		Brackets: extraBrackets, AutoClose: extraAutoClose(`"`), TabSize: 2,
		Tokenizer: &wordLexer{lineComments: []string{"#", "//"}, block: [2]string{"/*", "*/"}, quotes: `"`, escape: '\\', interp: true, calls: true, props: true, wordChars: "-", operators: "+-*/%=!<>|&?:",
			words: words(editor.TokenKeyword, "resource data variable output locals module provider terraform backend required_providers for_each count depends_on lifecycle dynamic content provisioner connection moved import check job group task service for in if",
				editor.TokenType, "string number bool list map set object tuple any",
				editor.TokenConstant, "true false null")},
	}
	groovyCodeLanguage = &editor.Language{
		Name: "Groovy", Extensions: []string{".groovy", ".gradle", ".gvy"}, Filenames: []string{"Jenkinsfile"}, LineComment: "//", BlockComment: [2]string{"/*", "*/"},
		Imports:  regexp.MustCompile(`^import\s`),
		Brackets: extraBrackets, AutoClose: extraAutoClose(`"'`), TabSize: 4,
		Tokenizer: &wordLexer{lineComments: []string{"//"}, block: [2]string{"/*", "*/"}, quotes: `"'`, escape: '\\', multiline: true, interp: true, calls: true, capitalTypes: true, decorator: '@', operators: "+-*/%=!<>|&?:~",
			words: words(editor.TokenKeyword, "abstract as assert break case catch class continue def default do else enum extends final finally for if implements import in instanceof interface new package private protected public return static super switch this throw throws trait try var while pipeline agent stages stage steps post environment options parameters triggers tools when script node sh bat echo",
				editor.TokenType, "boolean byte char double float int long short void String Object",
				editor.TokenConstant, "true false null")},
	}
	cmakeCodeLanguage = &editor.Language{
		Name: "CMake", Extensions: []string{".cmake"}, Filenames: []string{"CMakeLists.txt"}, LineComment: "#",
		Brackets: []editor.BracketPair{{Open: "(", Close: ")"}}, AutoClose: extraAutoClose(`"`), TabSize: 2,
		Tokenizer: &wordLexer{lineComments: []string{"#"}, quotes: `"`, escape: '\\', multiline: true, interp: true, calls: true, fold: true,
			words: words(editor.TokenKeyword, "if elseif else endif foreach endforeach while endwhile function endfunction macro endmacro return break continue",
				editor.TokenConstant, "on off true false yes no y n ignore notfound and or not public private interface required")},
	}
	logCodeLanguage = &editor.Language{
		Name: "Log", Extensions: []string{".log", ".out"}, Filenames: []string{"syslog", "messages", "dmesg"},
		Tokenizer: editor.TokenizerFunc(lexLog),
	}
	extraCodeLanguages = []*editor.Language{powershellCodeLanguage, batchCodeLanguage, perlCodeLanguage, hclCodeLanguage, groovyCodeLanguage, cmakeCodeLanguage, logCodeLanguage}

	// appCodeLanguages are the languages of this app's own, which go before
	// MyGo's.
	appCodeLanguages = append(append([]*editor.Language{}, configCodeLanguages...), extraCodeLanguages...)

	extraBrackets = []editor.BracketPair{{Open: "(", Close: ")"}, {Open: "[", Close: "]"}, {Open: "{", Close: "}"}}
	notInCode     = []editor.TokenKind{editor.TokenString, editor.TokenComment}
)

// codeAliases are files MyGo's languages read but do not claim: by
// extension, then by name.
var codeAliases = map[string]string{
	".jsonl": "JSON", ".ndjson": "JSON", ".geojson": "JSON", ".har": "JSON", ".code-workspace": "JSON",
	".jsp": "HTML", ".cshtml": "HTML", ".razor": "HTML", ".ejs": "HTML", ".hbs": "HTML",
	".config": "XML", ".xaml": "XML", ".props": "XML", ".targets": "XML", ".vbproj": "XML", ".fsproj": "XML", ".wsdl": "XML", ".pom": "XML",
	".pyx": "Python", ".zshenv": "Shell", ".bash_aliases": "Shell", ".bash_logout": "Shell",
	"vagrantfile": "Ruby", "brewfile": "Ruby", ".gitmodules": "TOML",
}

func extraAutoClose(quotes string) []editor.BracketPair {
	out := append([]editor.BracketPair{}, extraBrackets...)
	for _, q := range quotes {
		out = append(out, editor.BracketPair{Open: string(q), Close: string(q), NotIn: notInCode})
	}
	return out
}

// words maps each word of the lists to its kind: a kind, then a list of
// words separated by spaces, and so on.
func words(kinds ...any) map[string]editor.TokenKind {
	out := map[string]editor.TokenKind{}
	for i := 0; i+1 < len(kinds); i += 2 {
		for _, w := range strings.Fields(kinds[i+1].(string)) {
			out[w] = kinds[i].(editor.TokenKind)
		}
	}
	return out
}

// wordLexer is a language's lexer from a few facts of its syntax. Its
// state between lines is 1 in a block comment, or the quote of a string
// that goes on (multiline).
type wordLexer struct {
	lineComments  []string // to the end of the line, anywhere
	startComments []string // first on the line, ignoring case (REM)
	block         [2]string
	quotes        string // the quotes of strings
	rawQuotes     string // the quotes of strings without escapes or variables
	escape        byte   // escapes the next byte in a string
	multiline     bool   // strings go on to the next line
	interp        bool   // ${...} and sigil variables in strings
	sigils        string // what starts a variable, as $
	percentVars   bool   // %VAR%, %1 and !VAR!, as batch files'
	wordChars     string // characters other than letters, digits and _ in words
	fold          bool   // words ignore case
	calls         bool   // a word before ( is a function
	props         bool   // a word before = is a property
	capitalTypes  bool   // a capitalized word is a type
	verbNoun      bool   // Verb-Noun is a function, as PowerShell's cmdlets
	decorator     byte   // starts an annotation, as @
	operators     string
	words         map[string]editor.TokenKind
}

const wordLexerBlock = 1

func (lx *wordLexer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	emit := func(end int, kind editor.TokenKind) {
		if n := len(tokens); n != 0 && tokens[n-1].Kind == kind {
			tokens[n-1].End = end
		} else {
			tokens = append(tokens, editor.Token{End: end, Kind: kind})
		}
	}
	i := 0
	switch {
	case state == wordLexerBlock:
		j := strings.Index(line, lx.block[1])
		if j < 0 {
			emit(len(line), editor.TokenComment)
			return tokens, state
		}
		i = j + len(lx.block[1])
		emit(i, editor.TokenComment)
	case state != 0:
		var open bool
		i, open = lx.inString(line, 0, byte(state), emit)
		if open {
			return tokens, state
		}
	}
	if i == 0 {
		trimmed := strings.TrimLeft(line, " \t")
		for _, prefix := range lx.startComments {
			if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) &&
				(len(trimmed) == len(prefix) || trimmed[len(prefix)] == ' ' || trimmed[len(prefix)] == '\t' || prefix == "::") {
				emit(len(line), editor.TokenComment)
				return tokens, 0
			}
		}
	}
	for i < len(line) {
		tail := line[i:]
		c := tail[0]
		switch {
		case c == ' ' || c == '\t':
			i++
			emit(i, editor.TokenText)
			continue
		case lx.block[0] != "" && strings.HasPrefix(tail, lx.block[0]):
			j := strings.Index(tail[len(lx.block[0]):], lx.block[1])
			if j < 0 {
				emit(len(line), editor.TokenComment)
				return tokens, wordLexerBlock
			}
			i += len(lx.block[0]) + j + len(lx.block[1])
			emit(i, editor.TokenComment)
			continue
		case lx.lineComment(line, i):
			emit(len(line), editor.TokenComment)
			return tokens, 0
		case strings.IndexByte(lx.quotes, c) >= 0:
			emit(i+1, editor.TokenString)
			var open bool
			i, open = lx.inString(line, i+1, c, emit)
			if open {
				if lx.multiline {
					return tokens, uint64(c)
				}
				return tokens, 0
			}
			continue
		}
		if n := lx.variable(tail); n != 0 {
			kind := editor.TokenVariable
			if lx.words[strings.ToLower(tail[:n])] == editor.TokenConstant {
				kind = editor.TokenConstant
			}
			i += n
			emit(i, kind)
			continue
		}
		if c >= '0' && c <= '9' {
			n := 1
			for n < len(tail) && (isWordByte(tail[n]) || tail[n] == '.') {
				n++
			}
			i += n
			emit(i, editor.TokenNumber)
			continue
		}
		if lx.decorator != 0 && c == lx.decorator && len(tail) > 1 && isWordStart(tail[1]) {
			n := 2
			for n < len(tail) && (isWordByte(tail[n]) || tail[n] == '.') {
				n++
			}
			i += n
			emit(i, editor.TokenMeta)
			continue
		}
		if isWordStart(c) || c == '-' && lx.fold && len(tail) > 1 && isWordStart(tail[1]) && lx.words[strings.ToLower(lx.word(tail))] != 0 {
			n := len(lx.word(tail))
			i += n
			emit(i, lx.wordKind(tail[:n], line[i:]))
			continue
		}
		i++
		switch {
		case strings.IndexByte("{}[]();,.", c) >= 0:
			emit(i, editor.TokenPunctuation)
		case strings.IndexByte(lx.operators, c) >= 0:
			emit(i, editor.TokenOperator)
		default:
			emit(i, editor.TokenText)
		}
	}
	return tokens, 0
}

func (lx *wordLexer) lineComment(line string, i int) bool {
	for _, prefix := range lx.lineComments {
		if strings.HasPrefix(line[i:], prefix) {
			return true
		}
	}
	return false
}

// inString lexes the string after its opening quote q from i: where it
// ends, and whether it goes on past the line.
func (lx *wordLexer) inString(line string, i int, q byte, emit func(int, editor.TokenKind)) (int, bool) {
	raw := strings.IndexByte(lx.rawQuotes, q) >= 0
	for i < len(line) {
		c := line[i]
		switch {
		case c == q:
			i++
			emit(i, editor.TokenString)
			return i, false
		case !raw && lx.escape != 0 && c == lx.escape && i+1 < len(line):
			i += 2
			emit(i, editor.TokenEscape)
			continue
		case !raw && lx.interp && strings.HasPrefix(line[i:], "${"):
			end := strings.IndexByte(line[i:], '}')
			if end < 0 {
				end = len(line) - i - 1
			}
			i += end + 1
			emit(i, editor.TokenEscape)
			continue
		case !raw && lx.interp:
			if n := lx.variable(line[i:]); n != 0 {
				i += n
				emit(i, editor.TokenVariable)
				continue
			}
		}
		i++
		emit(i, editor.TokenString)
	}
	return i, true
}

// variable is the length of the variable at the start of s, or 0.
func (lx *wordLexer) variable(s string) int {
	if len(s) < 2 {
		return 0
	}
	if lx.percentVars && (s[0] == '%' || s[0] == '!') {
		switch {
		case s[0] == '%' && s[1] == '%' && len(s) > 2 && isWordStart(s[2]):
			return 3 // %%i
		case s[0] == '%' && (s[1] >= '0' && s[1] <= '9' || s[1] == '*' || s[1] == '~'):
			n := 2
			for n < len(s) && isWordByte(s[n]) {
				n++
			}
			return n // %1, %~dp0
		}
		if end := strings.IndexByte(s[1:], s[0]); end > 0 && !strings.ContainsAny(s[1:end+1], " \t\"") {
			return end + 2 // %PATH%, !VAR!
		}
		return 0
	}
	if strings.IndexByte(lx.sigils, s[0]) < 0 {
		return 0
	}
	if s[1] == '{' {
		if end := strings.IndexByte(s, '}'); end > 0 {
			return end + 1
		}
		return 0
	}
	if !isWordStart(s[1]) && !(s[0] == '$' && strings.IndexByte("_?^$", s[1]) >= 0) {
		return 0
	}
	n := 2
	for n < len(s) && (isWordByte(s[n]) || s[n] == ':' && lx.verbNoun && n+1 < len(s) && isWordStart(s[n+1])) {
		n++
	}
	return n
}

func (lx *wordLexer) word(s string) string {
	n := 1
	for n < len(s) && (isWordByte(s[n]) || strings.IndexByte(lx.wordChars, s[n]) >= 0) {
		n++
	}
	return s[:n]
}

// wordKind is the kind of word w, given the rest of the line after it.
func (lx *wordLexer) wordKind(w, rest string) editor.TokenKind {
	key := w
	if lx.fold {
		key = strings.ToLower(w)
	}
	if kind, ok := lx.words[key]; ok {
		return kind
	}
	next := strings.TrimLeft(rest, " \t")
	switch {
	case lx.calls && strings.HasPrefix(next, "("):
		return editor.TokenFunction
	case lx.verbNoun && strings.Contains(w, "-") && w[0] >= 'A' && w[0] <= 'Z':
		return editor.TokenFunction
	case lx.props && strings.HasPrefix(next, "=") && !strings.HasPrefix(next, "=="):
		return editor.TokenProperty
	case lx.capitalTypes && w[0] >= 'A' && w[0] <= 'Z':
		return editor.TokenType
	}
	return editor.TokenText
}

func isWordStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isWordByte(c byte) bool { return isWordStart(c) || c >= '0' && c <= '9' }

var (
	logTime  = regexp.MustCompile(`^(?:\d{4}[-/]\d{2}[-/]\d{2}(?:[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)?|\d{2}:\d{2}:\d{2}(?:[.,]\d+)?|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+\d{1,2}\s+\d{2}:\d{2}:\d{2})`)
	logLevel = map[string]editor.TokenKind{
		"error": editor.TokenInvalid, "err": editor.TokenInvalid, "fatal": editor.TokenInvalid, "crit": editor.TokenInvalid, "critical": editor.TokenInvalid,
		"panic": editor.TokenInvalid, "emerg": editor.TokenInvalid, "alert": editor.TokenInvalid, "severe": editor.TokenInvalid, "failed": editor.TokenInvalid,
		"warn": editor.TokenType, "warning": editor.TokenType,
		"info": editor.TokenInserted, "notice": editor.TokenInserted, "ok": editor.TokenInserted,
		"debug": editor.TokenComment, "trace": editor.TokenComment, "verbose": editor.TokenComment,
	}
)

// lexLog colors a log's times, levels, strings and numbers.
func lexLog(line string, _ uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	emit := func(end int, kind editor.TokenKind) {
		if n := len(tokens); n != 0 && tokens[n-1].Kind == kind {
			tokens[n-1].End = end
		} else {
			tokens = append(tokens, editor.Token{End: end, Kind: kind})
		}
	}
	for i := 0; i < len(line); {
		tail := line[i:]
		c := tail[0]
		boundary := i == 0 || !isWordByte(line[i-1])
		if boundary && (c >= '0' && c <= '9' || c == 'J' || c == 'F' || c == 'M' || c == 'A' || c == 'S' || c == 'O' || c == 'N' || c == 'D') {
			if m := logTime.FindString(tail); m != "" {
				i += len(m)
				emit(i, editor.TokenComment)
				continue
			}
		}
		switch {
		case c == '"':
			end := strings.IndexByte(tail[1:], '"')
			if end < 0 {
				end = len(tail) - 2
			}
			i += end + 2
			emit(i, editor.TokenString)
		case boundary && c >= '0' && c <= '9':
			n := 1
			for n < len(tail) && (isWordByte(tail[n]) || tail[n] == '.' || tail[n] == ':') {
				n++
			}
			i += n
			emit(i, editor.TokenNumber)
		case boundary && isWordStart(c):
			n := 1
			for n < len(tail) && isWordByte(tail[n]) {
				n++
			}
			kind, ok := logLevel[strings.ToLower(tail[:n])]
			if !ok {
				kind = editor.TokenText
			}
			i += n
			emit(i, kind)
		default:
			i++
			emit(i, editor.TokenText)
		}
	}
	return tokens, 0
}
