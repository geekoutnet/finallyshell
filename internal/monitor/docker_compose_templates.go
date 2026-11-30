package monitor

import (
	"encoding/base64"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
)

func ValidComposeSourcePath(file string) bool {
	return strings.HasPrefix(file, "/") && file != "/" && path.Clean(file) == file && composePathText(file)
}

func IsComposeYAML(file string) bool {
	switch strings.ToLower(path.Ext(file)) {
	case ".yml", ".yaml":
		return true
	}
	return false
}

func ComposeScanScript(dir string, recursive bool) (string, error) {
	if !ValidComposeSourcePath(dir) {
		return "", errors.New("invalid Compose scan directory")
	}
	depth := 1
	if recursive {
		depth = 6
	}
	return scriptHead + `dir=` + dockerQuote(dir) + `
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
find "$dir" -mindepth 1 -maxdepth ` + strconv.Itoa(depth) + ` \( -name .git -o -name node_modules \) -prune -o -type f \( -iname '*.yml' -o -iname '*.yaml' \) -size -1048577c -print0 -quit >/dev/null || exit 1
find "$dir" -mindepth 1 -maxdepth ` + strconv.Itoa(depth) + ` \( -name .git -o -name node_modules \) -prune -o -type f \( -iname '*.yml' -o -iname '*.yaml' \) -size -1048577c -print0 | head -z -n 500
`, nil
}

func ParseComposeScan(dir, output string) []string {
	var files []string
	for file := range strings.SplitSeq(output, "\x00") {
		if ValidComposeSourcePath(file) && IsComposeYAML(file) && strings.HasPrefix(file, dir+"/") {
			files = append(files, file)
		}
		if len(files) == 500 {
			break
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}

func (cli ComposeCLI) TemplateCommand(yaml, env string, action ComposeAction) (DockerInput, error) {
	if action != ComposePull && action != ComposeValidate || len(yaml) == 0 || len(yaml) > 1<<20 || len(env) > 1<<20 || strings.ContainsRune(yaml, 0) || strings.ContainsRune(env, 0) {
		return DockerInput{}, errors.New("invalid Compose template operation")
	}
	command, err := cli.Script(Compose{Project: "fs-template", Dir: "/tmp", Files: []string{"compose.yaml"}}, action, ComposeOptions{})
	if err != nil {
		return DockerInput{}, err
	}
	// Read the two documents as single lines from stdin, never from the command line.
	command = strings.Replace(command, "cd '/tmp' || exit 1", `umask 077
dir=$(mktemp -d) || exit 1
trap 'rm -f -- "$dir/compose.yaml" "$dir/.env"; rmdir -- "$dir"' EXIT
trap 'exit 130' INT TERM HUP
cd "$dir" || exit 1
IFS= read -r yaml && IFS= read -r env || exit 1
printf '%s' "$yaml" | base64 -d >compose.yaml || exit 1
printf '%s' "$env" | base64 -d >.env || exit 1`, 1)
	return DockerInput{script: command, input: base64.StdEncoding.EncodeToString([]byte(yaml)) + "\n" + base64.StdEncoding.EncodeToString([]byte(env)) + "\n"}, nil
}
