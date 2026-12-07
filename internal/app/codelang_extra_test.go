package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

// tokenAt is the kind of the token holding byte i of tokens' line.
func tokenAt(tokens []editor.Token, i int) (editor.TokenKind, int) {
	for _, token := range tokens {
		if token.End > i {
			return token.Kind, token.End
		}
	}
	return editor.TokenText, -1
}

func TestExtraCodeLanguages(t *testing.T) {
	for _, sample := range []struct {
		path, name, text, word string
		kind                   editor.TokenKind
	}{
		{"/opt/deploy.ps1", "PowerShell", "$name = Get-Item -Path $env:TEMP", "$name", editor.TokenVariable},
		{"/opt/deploy.ps1", "PowerShell", "$name = Get-Item -Path $env:TEMP", "Get-Item", editor.TokenFunction},
		{"/opt/deploy.ps1", "PowerShell", "$name = Get-Item -Path $env:TEMP", "$env:TEMP", editor.TokenVariable},
		{"/opt/deploy.psm1", "PowerShell", "if ($a -eq $true) { return }", "-eq", editor.TokenKeyword},
		{"/opt/deploy.ps1", "PowerShell", "if ($a -eq $true) { return }", "$true", editor.TokenConstant},
		{"/opt/deploy.ps1", "PowerShell", `Write-Host "hi $user"`, "$user", editor.TokenVariable},
		{"/opt/deploy.ps1", "PowerShell", "'no $var here'", "$var", editor.TokenString},
		{"C:/run.bat", "Batch", "REM build it", "build", editor.TokenComment},
		{"C:/run.cmd", "Batch", ":: note", "note", editor.TokenComment},
		{"C:/run.bat", "Batch", "set PATH=%PATH%;C:\\bin", "%PATH%", editor.TokenVariable},
		{"C:/run.bat", "Batch", "for %%i in (*.txt) do echo %%i", "%%i", editor.TokenVariable},
		{"C:/run.bat", "Batch", "IF EXIST out GOTO done", "EXIST", editor.TokenKeyword},
		{"/usr/lib/x.pl", "Perl", "my @files = glob('*');", "@files", editor.TokenVariable},
		{"/usr/lib/X.pm", "Perl", "sub run { print \"$x\\n\"; }", "sub", editor.TokenKeyword},
		{"/infra/main.tf", "HCL / Terraform", `resource "aws_instance" "web" {`, "resource", editor.TokenKeyword},
		{"/infra/main.tf", "HCL / Terraform", `  ami = "ami-${var.id}"`, "ami", editor.TokenProperty},
		{"/infra/main.tf", "HCL / Terraform", `  ami = "ami-${var.id}"`, "${var.id}", editor.TokenEscape},
		{"/srv/app/Jenkinsfile", "Groovy", "pipeline { agent any }", "pipeline", editor.TokenKeyword},
		{"/srv/app/build.gradle", "Groovy", "@CompileStatic def run() {}", "@CompileStatic", editor.TokenMeta},
		{"/srv/app/CMakeLists.txt", "CMake", "add_executable(app main.c)", "add_executable", editor.TokenFunction},
		{"/srv/app/CMakeLists.txt", "CMake", `set(OUT "${CMAKE_BINARY_DIR}/x")`, "${CMAKE_BINARY_DIR}", editor.TokenEscape},
		{"/var/log/app.log", "Log", "2026-12-07 10:00:01,123 ERROR db down", "2026-12-07 10:00:01,123", editor.TokenComment},
		{"/var/log/app.log", "Log", "2026-12-07 10:00:01,123 ERROR db down", "ERROR", editor.TokenInvalid},
		{"/var/log/app.log.1", "Log", "[warn] disk 91%", "warn", editor.TokenType},
		{"/var/log/syslog", "Log", "Dec  7 10:00:01 web sshd[12]: Accepted key", "Dec  7 10:00:01", editor.TokenComment},
		{"/home/me/nohup.out", "Log", "INFO started", "INFO", editor.TokenInserted},
	} {
		t.Run(sample.path+" "+sample.word, func(t *testing.T) {
			lang := codeLanguage(sample.path, sample.text, "")
			if lang == nil || lang.Name != sample.name {
				t.Fatalf("language: %v", lang)
			}
			tokens, _ := lang.Tokenizer.Tokenize(sample.text, 0, nil)
			start := strings.Index(sample.text, sample.word)
			kind, end := tokenAt(tokens, start)
			if kind != sample.kind || end < start+len(sample.word) {
				t.Fatalf("%q: tokens %+v", sample.word, tokens)
			}
		})
	}
}

func TestExtraCodeLanguageStates(t *testing.T) {
	// A block comment and a string go on to the next lines.
	lang := powershellCodeLanguage
	_, state := lang.Tokenizer.Tokenize("<# a help", 0, nil)
	tokens, next := lang.Tokenizer.Tokenize("still help #> $x", state, nil)
	if state == 0 || next != 0 {
		t.Fatalf("comment states %d %d", state, next)
	}
	if kind, _ := tokenAt(tokens, 0); kind != editor.TokenComment {
		t.Fatalf("comment line: %+v", tokens)
	}
	if kind, _ := tokenAt(tokens, strings.Index("still help #> $x", "$x")); kind != editor.TokenVariable {
		t.Fatalf("after the comment: %+v", tokens)
	}
	_, state = groovyCodeLanguage.Tokenizer.Tokenize(`def s = "first`, 0, nil)
	tokens, next = groovyCodeLanguage.Tokenizer.Tokenize(`second" + x`, state, nil)
	if state == 0 || next != 0 {
		t.Fatalf("string states %d %d", state, next)
	}
	if kind, end := tokenAt(tokens, 0); kind != editor.TokenString || end != len(`second"`) {
		t.Fatalf("string line: %+v", tokens)
	}
	// HCL strings end with their line.
	if _, next := hclCodeLanguage.Tokenizer.Tokenize(`x = "open`, 0, nil); next != 0 {
		t.Fatal("HCL string went on")
	}
}

func TestCodeLanguageDetection(t *testing.T) {
	for _, sample := range []struct{ path, text, name string }{
		{"/etc/nginx/nginx.conf", "", "Nginx"},
		{"/srv/events.jsonl", "", "JSON"},
		{"/srv/Web.config", "", "XML"},
		{"/srv/Views/Index.cshtml", "", "HTML"},
		{"/srv/Vagrantfile", "", "Ruby"},
		{"/usr/local/bin/tool", "#!/usr/bin/env perl\n", "Perl"},
		{"/usr/local/bin/setup", "#!/usr/bin/pwsh\n", "PowerShell"},
		{"/var/log/auth.log", "", "Log"},
		{"/var/log/nginx/access.log", "", "Log"},
		{"/var/log/app/settings.json", "", "JSON"},
		{"/srv/README.md", "", "Markdown"},
		{"/srv/App.java", "", "Java"},
		{"/srv/Program.cs", "", "C#"},
		{"/srv/main.rs", "", "Rust"},
		{"/srv/app.py", "", "Python"},
		{"/srv/App.vue", "", "HTML"},
	} {
		if lang := codeLanguage(sample.path, sample.text, ""); lang == nil || lang.Name != sample.name {
			t.Errorf("%s: %v", sample.path, lang)
		}
	}
	if lang := codeLanguage("/srv/notes", "plain words", ""); lang != nil {
		t.Errorf("plain text: %v", lang.Name)
	}
	for _, name := range []string{"PowerShell", "batch", "Log", "groovy"} {
		if lang := codeLanguage("/srv/x", "", name); lang == nil || !strings.EqualFold(lang.Name, name) {
			t.Errorf("preferred %s: %v", name, lang)
		}
	}
}
