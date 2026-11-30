package app

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type composeSource uint8

const (
	composeFromBlank composeSource = iota
	composeFromTemplate
	composeFromFolder
	composeFromRemote
	composeFromLocal
	composeFromBackup
)

func composeSourceLabel(src composeSource) string {
	return [...]func() string{locales.DockerComposeXBlank, locales.DockerTplChoose, locales.DockerComposeXFolder,
		locales.DockerComposeXRemote, locales.DockerComposeXLocal, locales.DockerComposeXBackupSource}[src]()
}

func orComposeName(name string) string {
	if name == "" {
		return locales.DockerComposeXTemplateName()
	}
	return name
}

func composeProjectYAMLFields(c *ui.Context, d *composeDialog, height float32) {
	ui.Text(c, "compose.yaml").Bold()
	d.code.Theme = codeTheme()
	editor.View(c.Key("compose-yaml"), d.code).Height(min(195, max(105, height-460))).FillWidth()
	ui.Text(c, locales.DockerCmpEnv()).Bold()
	ui.TextArea(c, &d.env).Label(locales.DockerCmpEnv()).Height(54).FillWidth()
}

func applyComposeTemplate(d *composeDialog, entry config.ComposeTemplate) {
	d.source, d.templateID, d.sourceLoaded = composeFromTemplate, entry.ID, entry.Name
	d.code.Buffer.Set(entry.Compose)
	d.env, d.remark = entry.Env, entry.Remark
}

func (a *App) composeSourceFields(c *ui.Context, s *Session, d *composeDialog) {
	ui.MenuButton(c, composeSourceLabel(d.source), func(menu *ui.Menu) {
		for src := composeFromBlank; src <= composeFromBackup; src++ {
			reason := ""
			if src == composeFromBackup && s.docker.compose.cli.Flavor != monitor.ComposeV2 {
				reason = locales.DockerComposeXBackupDocker()
			}
			if menu.Item(composeSourceLabel(src)).Checked(src == d.source).Disabled(reason != "").Subtitle(reason).Chosen() && src != d.source {
				d.source, d.sourceLoaded, d.sourceFile, d.templateID = src, "", "", ""
				d.directory, d.validation, d.conflicts = nil, "", ""
				d.env, d.remark = "", ""
				d.code.Buffer.Set("")
				if src == composeFromBlank {
					d.code.Buffer.Set(composeStarter)
				} else if src == composeFromTemplate {
					a.loadComposeTemplates(s)
				} else if src == composeFromFolder {
					d.dir = s.files.cwd
				}
			}
		}
	}).Label(locales.DockerComposeXSource()).Disabled(d.checking).AlignSelf(ui.Start)
	switch d.source {
	case composeFromTemplate:
		p := &s.docker.compose.templates
		label := d.sourceLoaded
		if label == "" {
			label = locales.DockerTplChoose()
		}
		reason := ""
		switch {
		case p.loading:
			reason = locales.DockerReading()
		case p.err != nil:
			reason = p.err.Error()
		case len(p.rows) == 0:
			reason = locales.DockerTplEmpty()
		}
		ui.MenuButton(c, label, func(menu *ui.Menu) {
			for _, entry := range p.rows {
				if menu.Item(entry.Name).Subtitle(entry.Remark).Chosen() {
					applyComposeTemplate(d, entry.ComposeTemplate)
					d.conflicts = composeConflicts(entry.Compose, s.overview.docker.d.Containers)
				}
			}
		}).Label(locales.DockerTplTitle()).Disabled(reason != "" || d.checking).Tooltip(reason).MaxWidth(320)
	case composeFromRemote, composeFromBackup:
		label := locales.DockerComposeXPath()
		if d.source == composeFromBackup {
			label = locales.DockerComposeXArchivePath()
		}
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ui.TextInput(c, &d.sourceFile).Label(label).Placeholder(label).Grow(1).MinWidth(0).Disabled(d.checking)
			if d.source == composeFromRemote {
				a.composeBrowseButton(c, s, d, false)
				if ui.Button(c, locales.DockerComposeXLoad()).Disabled(d.checking).Clicked() {
					a.loadComposeRemote(s, d)
				}
			}
			if d.source == composeFromBackup && ui.Button(c, locales.DockerComposeXUpload()).Disabled(d.checking || s.sftp == nil).Tooltip(locales.DockerCmpSftpRequired()).Clicked() {
				a.pickComposeBackupUpload(s, d, nil)
			}
		})
		if d.source == composeFromBackup {
			widgets.Muted(c, locales.DockerComposeXRestoreCreate())
		}
	case composeFromLocal:
		ui.Row(c).Gap(8).Wrap().Children(func() {
			if ui.Button(c, locales.DockerComposeXChoose()).Disabled(d.checking).Clicked() {
				a.pickComposeLocal(s, d, false)
			}
			if ui.Button(c, locales.DockerComposeXLoadEnv()).Disabled(d.checking).Clicked() {
				a.pickComposeLocal(s, d, true)
			}
		})
	case composeFromFolder:
		widgets.Muted(c, locales.DockerComposeXFolderHelp())
		a.composeBrowseButton(c, s, d, true)
	}
	if (d.source == composeFromRemote || d.source == composeFromLocal) && d.sourceLoaded != "" {
		label := locales.DockerComposeXFileLoaded(d.sourceLoaded)
		widgets.Muted(c, label).SingleLine().Tooltip(label)
	}
}

func readComposeText(file io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(file, config.ComposeTemplateLimit+1))
	if err != nil {
		return "", err
	}
	if !config.ValidComposeTemplateText(string(data)) {
		return "", errors.New("invalid Compose file size or encoding")
	}
	return string(data), nil
}

func readLocalComposeText(file string) (string, error) {
	handle, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	if info, err := handle.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("expected a regular Compose file")
	}
	return readComposeText(handle)
}

func (remote composeSSHFiles) readText(ctx context.Context, filename string, optional bool) (string, error) {
	if !monitor.ValidComposeSourcePath(filename) || ctx.Err() != nil {
		return "", errors.New("invalid Compose file path")
	}
	if remote.sftp != nil {
		info, err := remote.sftp.Stat(filename)
		if err == nil {
			if !info.Mode().IsRegular() {
				return "", errors.New("expected a regular Compose file")
			}
			handle, err := remote.sftp.Open(filename)
			if err == nil {
				defer handle.Close()
				return readComposeText(handle)
			}
		} else if errors.Is(err, fs.ErrNotExist) && optional {
			return "", nil
		}
	}
	script := `[ -f "$1" ] || exit 1
tmp=$(head -c 1048577 -- "$1" | base64) || exit 1
[ -r "$1" ] || exit 1
printf '%s' "$tmp"`
	if optional {
		script = `[ -e "$1" ] || exit 0` + "\n" + script
	}
	out, err := remote.exec(ctx, false, script, filename, nil)
	if err != nil && ctx.Err() == nil {
		out, err = remote.exec(ctx, true, script, filename, nil)
	}
	if err != nil {
		return "", err
	}
	return readComposeText(base64.NewDecoder(base64.StdEncoding, strings.NewReader(out)))
}

func (a *App) composeReadFiles(s *Session) composeSSHFiles {
	p := a.sessionPrivilege(s)
	return composeSSHFiles{sftp: s.sftp, client: s.client, root: p.runner.Run, user: p.user}
}

func (a *App) loadComposeRemote(s *Session, d *composeDialog) {
	file := strings.TrimSpace(d.sourceFile)
	if !monitor.ValidComposeSourcePath(file) || !monitor.IsComposeYAML(file) {
		d.validation = locales.DockerComposeXInvalidPath()
		return
	}
	remote := a.composeReadFiles(s)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	d.checking, d.validation = true, ""
	go func() {
		defer cancel()
		yaml, err := remote.readText(ctx, file, false)
		var env string
		if err == nil {
			env, err = remote.readText(ctx, path.Join(path.Dir(file), ".env"), true)
		}
		a.post(func() { a.finishComposeSource(s, d, file, yaml, env, false, err) })
	}()
}

func (a *App) pickComposeLocal(s *Session, d *composeDialog, env bool) {
	d.checking, d.validation = true, ""
	title, kind, types := locales.DockerComposeXChoose(), locales.DockerTplFileType(), []string{"yaml", "yml"}
	if env {
		title, kind, types = locales.DockerComposeXLoadEnv(), ".env", nil
	}
	go func() {
		file, err := a.plat.OpenFileOfType(WindowMain, title, kind, types)
		var text string
		if err == nil && file != "" {
			text, err = readLocalComposeText(file)
		}
		a.post(func() { a.finishComposeSource(s, d, filepath.Base(file), text, "", env, err) })
	}()
}

func (a *App) finishComposeSource(s *Session, d *composeDialog, file, yaml, env string, envOnly bool, err error) {
	if s.docker.compose.dialog != d || s.client != d.client {
		return
	}
	d.checking = false
	if err != nil {
		d.validation = composeOutputError(err)
	} else if file != "" && file != "." {
		if envOnly {
			d.env = yaml
			return
		}
		d.code.Buffer.Set(yaml)
		d.sourceLoaded = file
		if d.source == composeFromRemote {
			d.env = env
		}
		d.conflicts = composeConflicts(yaml, s.overview.docker.d.Containers)
	}
}

func composeConflicts(text string, containers []monitor.Container) string {
	services, _ := config.ComposeTemplateServices(text)
	var conflicts []string
	for _, service := range services {
		for _, ct := range containers {
			if service.ContainerName != "" && service.ContainerName == ct.Name {
				conflicts = append(conflicts, ct.Name)
			}
			for _, entry := range service.Ports {
				port := composePublishedPort(entry)
				for _, published := range ct.Ports {
					if port != 0 && port == published.HostPort {
						conflicts = append(conflicts, strconv.Itoa(port))
					}
				}
			}
		}
	}
	slices.Sort(conflicts)
	return strings.Join(slices.Compact(conflicts), ", ")
}

func composePublishedPort(entry any) int {
	var published string
	switch x := entry.(type) {
	case string:
		last := strings.LastIndexByte(x, ':')
		if last == -1 {
			return 0
		}
		left := x[:last]
		published = left[strings.LastIndexByte(left, ':')+1:]
	case map[string]any:
		switch p := x["published"].(type) {
		case string:
			published = p
		case uint64:
			published = strconv.FormatUint(p, 10)
		case int:
			published = strconv.Itoa(p)
		}
	}
	n, _ := strconv.Atoi(published)
	if n < 1 || n > 65535 {
		return 0
	}
	return n
}

func (a *App) registerComposeFolder(s *Session, d *composeDialog, project monitor.ComposeProject) {
	if d.dir == "" {
		d.validation = locales.DockerComposeXInvalidPath()
		return
	}
	script, err := monitor.ComposeScanScript(project.Dir, false)
	if err != nil {
		d.validation = locales.DockerComposeXInvalidPath()
		return
	}
	d.project = project
	cli, client, run := s.docker.compose.cli, s.client, a.composeRunner(s)
	registry, deploy := composeRegistryPath(s), d.deploy
	empty := locales.DockerTplScanEmpty()
	a.startComposeWork(s, d, true, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		out, err := run(ctx, client, script, nil)
		if err != nil {
			return out, err, false, false
		}
		files := monitor.ParseComposeScan(project.Dir, out)
		for _, preferred := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
			if slices.Contains(files, path.Join(project.Dir, preferred)) {
				project.Files = []string{preferred}
				for _, override := range []string{"compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml"} {
					if slices.Contains(files, path.Join(project.Dir, override)) {
						project.Files = append(project.Files, override)
						break
					}
				}
				break
			}
		}
		if len(project.Files) == 1 && !slices.Contains(files, path.Join(project.Dir, project.Files[0])) {
			if len(files) != 1 {
				return "", errors.New(empty), false, false
			}
			project.Files = []string{path.Base(files[0])}
		}
		validate, err := cli.Script(project.Compose, monitor.ComposeValidate, monitor.ComposeOptions{})
		if err != nil {
			return "", err, false, false
		}
		out, err = run(ctx, client, validate, report)
		if err != nil {
			return out, err, false, false
		}
		if err := updateComposeRegistry(registry, composeRegistration{Project: project.Project, Dir: project.Dir, Files: project.Files}, false); err != nil {
			return out, err, false, false
		}
		if deploy {
			up, err := cli.Script(project.Compose, monitor.ComposeUp, monitor.ComposeOptions{})
			if err != nil {
				return out, err, false, true
			}
			output, err := run(ctx, client, up, report)
			return out + output, err, false, true
		}
		return out, nil, false, true
	})
}
