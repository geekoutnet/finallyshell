package app

import (
	"maps"
	"slices"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (list *ctrList) hostAnnotations(host *config.Host) {
	list.notes, list.pinned = nil, nil
	if host != nil {
		list.notes, list.pinned = host.DockerNotes, host.DockerPinned
	}
}

func ctrListMetadataReason(a *App, s *Session, ct *monitor.Container) string {
	if s.Host == nil || !monitor.ValidName(ct.Name) || a.hosts.Host(s.Host.ID) == nil {
		return locales.DockerCtrLSavedHost()
	}
	return ""
}

// changeCtrAnnotations copies the map and slice before saving, so a failed
// write can restore the store and open sessions still see the previous data.
func (a *App) changeCtrAnnotations(s *Session, change func(*config.Host)) error {
	if s.Host == nil {
		return nil
	}
	host := a.hosts.Host(s.Host.ID)
	if host == nil {
		return nil
	}
	notes, pinned := host.DockerNotes, host.DockerPinned
	host.DockerNotes, host.DockerPinned = maps.Clone(notes), slices.Clone(pinned)
	change(host)
	if err := a.saveHosts(a.hosts); err != nil {
		host.DockerNotes, host.DockerPinned = notes, pinned
		return err
	}
	for _, session := range a.sessions {
		if session.Host != nil && session.Host.ID == host.ID && session.Host != host {
			session.Host.DockerNotes, session.Host.DockerPinned = maps.Clone(host.DockerNotes), slices.Clone(host.DockerPinned)
		}
	}
	return nil
}

func (a *App) setCtrNote(s *Session, name, note string) error {
	return a.changeCtrAnnotations(s, func(host *config.Host) {
		if note == "" {
			delete(host.DockerNotes, name)
			return
		}
		if host.DockerNotes == nil {
			host.DockerNotes = make(map[string]string)
		}
		host.DockerNotes[name] = note
	})
}

// updateCtrAnnotationNames runs only after Docker confirms a rename or removal.
// The removal list has an empty replacement name.
func (a *App) updateCtrAnnotationNames(s *Session, oldNames []string, replacement string) {
	if s.Host == nil {
		return
	}
	if !slices.ContainsFunc(oldNames, func(name string) bool {
		_, noted := s.Host.DockerNotes[name]
		return noted || slices.Contains(s.Host.DockerPinned, name)
	}) {
		return
	}
	if err := a.changeCtrAnnotations(s, func(host *config.Host) {
		for _, name := range oldNames {
			if name == replacement {
				continue
			}
			if note, ok := host.DockerNotes[name]; ok && replacement != "" {
				host.DockerNotes[replacement] = note
			}
			delete(host.DockerNotes, name)
			if replacement == "" {
				host.DockerPinned = slices.DeleteFunc(host.DockerPinned, func(pin string) bool { return pin == name })
				continue
			}
			if index := slices.Index(host.DockerPinned, name); index >= 0 {
				host.DockerPinned[index] = replacement
			}
		}
	}); err != nil {
		a.notify(locales.DockerCtrLSaveFailed(err.Error()))
	}
}

type ctrNoteDialog struct {
	name, value, err string
	returnTo         *containerDialog
}

func (a *App) openCtrNote(s *Session, ct *monitor.Container) {
	note := &ctrNoteDialog{name: ct.Name, value: s.Host.DockerNotes[ct.Name], returnTo: a.ctrDlg}
	a.ctrDlg = &containerDialog{s: s, note: note}
}

func (a *App) ctrNoteView(c *ui.Context, dialog *containerDialog) {
	d := dialog.note
	open := true
	ui.Modal(c, &open, func() {
		w, _ := c.Size()
		ui.Column(c).Width(min(max(w-64, 260), 480)).Gap(10).Children(func() {
			ui.Text(c, locales.DockerCtrLEditNote()).FontSize(16).Bold()
			widgets.Muted(c, d.name).SingleLine().Tooltip(d.name)
			ctrArea(c, locales.DockerCtrLNote(), "", &d.value, false)
			if d.err != "" {
				ui.Text(c, d.err).TextColor(theme.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, locales.Save()).Clicked() {
					if err := a.setCtrNote(dialog.s, d.name, strings.TrimSpace(d.value)); err != nil {
						d.err = locales.DockerCtrLSaveFailed(err.Error())
					} else {
						open = false
					}
				}
			})
		})
	})
	if !open && a.ctrDlg == dialog {
		a.ctrDlg = d.returnTo
	}
}

func (a *App) ctrListMenuItems(menu *ui.Menu, s *Session, ct *monitor.Container) {
	menu.Separator()
	metadataReason := ctrListMetadataReason(a, s, ct)
	if menu.Item(locales.DockerCtrLEditNote()).Disabled(metadataReason != "").Subtitle(metadataReason).Chosen() {
		a.openCtrNote(s, ct)
	}
	pin, pinned := locales.DockerCtrLPin(), s.Host != nil && slices.Contains(s.Host.DockerPinned, ct.Name)
	if pinned {
		pin = locales.DockerCtrLUnpin()
	}
	if menu.Item(pin).Disabled(metadataReason != "").Subtitle(metadataReason).Chosen() {
		if err := a.changeCtrAnnotations(s, func(host *config.Host) {
			if pinned {
				host.DockerPinned = slices.DeleteFunc(host.DockerPinned, func(name string) bool { return name == ct.Name })
			} else {
				host.DockerPinned = append(host.DockerPinned, ct.Name)
			}
		}); err != nil {
			a.notify(locales.DockerCtrLSaveFailed(err.Error()))
		}
	}
	reason := ctrTopReason(dockerRowTarget(s, ct), ct)
	if menu.Item(locales.DockerCtrLProcesses()).Disabled(reason != "").Subtitle(reason).Chosen() {
		d := &containerDialog{s: s, id: ct.ID, topOnly: true}
		a.ctrDlg = d
		a.loadCtrTop(d, ct)
	}
	reason = ""
	if len(ct.Inspect) == 0 {
		reason = locales.DockerCtrInspectMissing()
	}
	if menu.Item(locales.DockerCtrLInspect()).Disabled(reason != "").Subtitle(reason).Chosen() {
		a.ctrDlg = &containerDialog{s: s, id: ct.ID, inspect: true}
	}
}
