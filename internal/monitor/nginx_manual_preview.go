package monitor

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrNginxManualPreviewUnavailable means the remote host lacks the supported reader.
	ErrNginxManualPreviewUnavailable = errors.New("nginx manual preview requires Linux and /usr/bin/python3")
	errNginxManualPath               = errors.New("invalid or sensitive nginx manual preview path")
	errNginxManualRead               = errors.New("could not safely read nginx manual preview")
	errNginxManualOutput             = errors.New("nginx manual preview output was invalid, too large, or potentially sensitive")
)

var nginxManualSensitivePath = regexp.MustCompile(`(?i)(?:^|[._+@-])(?:private|privkey|keys?|pem|p12|pfx|credentials?|secrets?|tokens?|pass(?:word|wd)s?|htpasswd|shadow|gshadow)(?:[._+@-]|$)`)
var nginxManualCredential = regexp.MustCompile(`(?im)^PuTTY-User-Key-File-\d+:|-----BEGIN PGP PRIVATE KEY BLOCK-----|^\s*[^#\s:]+:(?:\$[A-Za-z0-9]+\$|\{(?:PLAIN|SHA|SSHA|CRYPT)\})|\b(?:access[_-]?token|client[_-]?secret|pass(?:word|wd|phrase))\s*(?:[:=]|['"]?[ \t]+)[ \t]*[^$\s;]`)

const nginxManualFrame = "NGINX_MANUAL_PREVIEW_V1 "
const nginxManualUnavailable = nginxManualFrame + "unavailable\n"

// O_PATH pins the directory and leaf inodes without following links. In
// particular, a FIFO or device never gets opened for I/O. Reopen only the
// verified regular inode via the kernel's descriptor link, not the user path.
const nginxManualReader = `import os, stat, sys

if sys.platform != "linux" or not hasattr(os, "O_PATH"):
    sys.stdout.write("` + nginxManualFrame + `unavailable\n")
    sys.exit(0)

limit, path = int(sys.argv[1]), sys.argv[2]
parts = path[1:].split("/")
flags = os.O_PATH | os.O_NOFOLLOW
try:
    parent = os.open("/", flags | os.O_DIRECTORY)
    for part in parts[:-1]:
        child = os.open(part, flags | os.O_DIRECTORY, dir_fd=parent)
        os.close(parent)
        parent = child
    leaf = os.open(parts[-1], flags, dir_fd=parent)
    os.close(parent)
    meta = os.fstat(leaf)
    if not stat.S_ISREG(meta.st_mode) or meta.st_nlink != 1 or meta.st_size > limit:
        sys.exit(1)
    with open(os.open("/proc/self/fd/%d" % leaf, os.O_RDONLY | os.O_NONBLOCK), "rb", buffering=0) as stream:
        opened = os.fstat(stream.fileno())
        if (opened.st_dev, opened.st_ino) != (meta.st_dev, meta.st_ino):
            sys.exit(1)
        data = stream.read(limit + 1)
        end = os.fstat(stream.fileno())
        if (len(data) > limit or len(data) != meta.st_size or end.st_nlink != 1 or
                (end.st_size, end.st_mtime_ns, end.st_ctime_ns) !=
                (meta.st_size, meta.st_mtime_ns, meta.st_ctime_ns)):
            sys.exit(1)
except OSError:
    sys.exit(1)

sys.stdout.buffer.write(("` + nginxManualFrame + `%d\n" % len(data)).encode("ascii"))
sys.stdout.buffer.write(data)
`

// ReadNginxManualConfig reads one explicitly chosen .conf file using the
// ordinary SSH user's permissions. It does not expand includes, infer Nginx
// instance ownership, or guarantee that the text contains no secrets. Known
// sensitive proxy_set_header names are refused even for empty or variable values.
func ReadNginxManualConfig(ctx context.Context, run func(context.Context, string) (string, string, error), file string) (string, error) {
	if !ValidNginxPath(file) || !ValidLogPath(file) || !strings.HasSuffix(file, ".conf") {
		return "", errNginxManualPath
	}
	root, _, _ := strings.Cut(file[1:], "/")
	switch root {
	case "proc", "sys", "dev":
		return "", errNginxManualPath
	}
	for part := range strings.SplitSeq(strings.ToLower(file[1:]), "/") {
		switch part {
		case ".aws", ".git", ".kube", ".docker":
			return "", errNginxManualPath
		}
		if nginxManualSensitivePath.MatchString(part) {
			return "", errNginxManualPath
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	const python = "/usr/bin/python3"
	script := "if [ ! -x " + privilegeQuote(python) + " ]; then\n" +
		SystemCommand("printf", "%s", nginxManualUnavailable) + "\nexit 0\nfi\n" +
		"exec " + SystemCommand(python, "-I", "-S", "-c", nginxManualReader, strconv.Itoa(SystemEditLimit), file) + "\n"
	stdout, stderr, err := run(ctx, script)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err != nil || stderr != "" {
		return "", errNginxManualRead
	}
	if stdout == nginxManualUnavailable {
		return "", ErrNginxManualPreviewUnavailable
	}
	frame, ok := strings.CutPrefix(stdout, nginxManualFrame)
	length, text, complete := strings.Cut(frame, "\n")
	if !ok || !complete || len(text) > SystemEditLimit || length != strconv.Itoa(len(text)) || !utf8.ValidString(text) {
		return "", errNginxManualOutput
	}
	for _, r := range text {
		if (unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n') || unicode.Is(unicode.Cf, r) {
			return "", errNginxManualOutput
		}
	}
	if !NginxConfigSafe(text) || nginxManualCredential.MatchString(text) || !nginxManualHeadersSafe(text) {
		return "", errNginxManualOutput
	}
	return text, nil
}

func nginxManualHeadersSafe(text string) bool {
	tokens, err := nginxTokens(text)
	if err != nil {
		return false
	}
	for i, token := range tokens {
		if token.mark != 0 || (i > 0 && tokens[i-1].mark == 0) || !strings.EqualFold(token.word, "proxy_set_header") {
			continue
		}
		if i+1 == len(tokens) || tokens[i+1].mark != 0 {
			continue
		}
		switch strings.ToLower(tokens[i+1].word) {
		case "authorization", "proxy-authorization", "cookie", "x-api-key":
			return false
		}
	}
	return true
}
