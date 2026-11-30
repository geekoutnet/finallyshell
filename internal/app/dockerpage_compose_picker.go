package app

import (
	"context"
	"path"
	"slices"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type composeSourcePicker struct {
	dir, input string
	folders    bool
	rows       []composePickerRow
	loading    bool
	err        string
	list       ui.ListState
	row        int
}

type composePickerRow struct {
	name string
	dir  bool
}

func (a *App) composeBrowseButton(c *ui.Context, s *Session, d *composeDialog, folders bool) {
	reason := composeBackupSFTPReason(s, "")
	if ui.Button(c, locales.DockerComposeXBrowse()).Disabled(d.checking || reason != "").Tooltip(reason).AlignSelf(ui.Start).Clicked() {
		p := &composeSourcePicker{folders: folders, row: -1}
		d.picker = p
		dir := s.files.cwd
		if folders && monitor.ValidComposeSourcePath(d.dir) {
			dir = d.dir
		} else if !folders && monitor.ValidComposeSourcePath(d.sourceFile) {
			dir = path.Dir(d.sourceFile)
		}
		if dir == "" {
			dir = "/"
		}
		a.readComposePicker(s, d, dir)
	}
}

func (a *App) readComposePicker(s *Session, d *composeDialog, dir string) {
	p, client := d.picker, s.sftp
	if p == nil || client == nil {
		return
	}
	if dir != "/" && !monitor.ValidComposeSourcePath(dir) {
		p.err = locales.DockerComposeXInvalidPath()
		return
	}
	p.loading, p.input, p.err = true, dir, ""
	folders := p.folders
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		files, err := client.ReadDirContext(ctx, dir)
		var rows []composePickerRow
		if dir != "/" {
			rows = append(rows, composePickerRow{"..", true})
		}
		for _, file := range files {
			if file.IsDir() || !folders && file.Mode().IsRegular() && monitor.IsComposeYAML(file.Name()) {
				rows = append(rows, composePickerRow{file.Name(), file.IsDir()})
			}
		}
		slices.SortFunc(rows, func(l, r composePickerRow) int {
			if l.dir != r.dir {
				if l.dir {
					return -1
				}
				return 1
			}
			return strings.Compare(l.name, r.name)
		})
		a.post(func() {
			if s.docker.compose.dialog != d || d.picker != p || s.sftp != client {
				return
			}
			p.loading = false
			if err != nil {
				p.err = err.Error()
				return
			}
			p.dir, p.input, p.row, p.rows = dir, dir, -1, rows
		})
	}()
}

func (a *App) composePickerView(c *ui.Context, s *Session, d *composeDialog, height float32) {
	p := d.picker
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		label := locales.DockerComposeXPath()
		input := ui.TextInput(c, &p.input).Label(label).Placeholder(label).Grow(1).MinWidth(0).Disabled(p.loading)
		if ui.Button(c, locales.DockerCtrGo()).Disabled(p.loading).Clicked() || !p.loading && input.Submitted() {
			a.readComposePicker(s, d, strings.TrimSpace(p.input))
		}
	})
	if p.err != "" {
		ui.Text(c, p.err).SingleLine().TextColor(theme.Danger).Tooltip(p.err)
	}
	if p.loading {
		ui.Spinner(c).Label(locales.DockerReading())
	}
	rows := p.rows
	p.list.Selected = &p.row
	p.list.Key = func(i int) any { return rows[i].name }
	p.list.Label = func(i int) string { return rows[i].name }
	view := ui.List(c, &p.list, len(rows), func(i int) {
		ui.Row(c).FillWidth().Padding(4, 8).Children(func() {
			name := rows[i].name
			if rows[i].dir {
				name += "/"
			}
			ui.Text(c, name).SingleLine().Tooltip(name)
		})
	}).Height(min(320, max(150, height-255))).FillWidth()
	valid := !p.loading && p.row >= 0 && p.row < len(rows)
	if valid && view.Submitted() {
		row := rows[p.row]
		file := path.Join(p.dir, row.name)
		if row.dir {
			a.readComposePicker(s, d, file)
		} else {
			d.picker, d.sourceFile = nil, file
			a.loadComposeRemote(s, d)
		}
	}
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
		if p.folders {
			widgets.Muted(c, p.dir).SingleLine().Tooltip(p.dir).Grow(1).MinWidth(0)
		}
		if ui.Button(c, locales.Cancel()).Clicked() {
			d.picker = nil
		}
		label := locales.DockerComposeXChoose()
		if p.folders {
			label = locales.DockerComposeXChooseFolder()
		}
		if ui.PrimaryButton(c, label).Disabled(p.loading || p.folders && !monitor.ValidComposeSourcePath(p.dir) || !p.folders && (!valid || rows[p.row].dir)).Clicked() {
			d.picker = nil
			if p.folders {
				d.dir = p.dir
			} else {
				d.sourceFile = path.Join(p.dir, rows[p.row].name)
				a.loadComposeRemote(s, d)
			}
		}
	})
}
