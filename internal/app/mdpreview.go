package app

// The preview of a Markdown file, as WebStorm's and VS Code's: three
// buttons at the right of the toolbar show the editor only, the editor
// and the preview side by side (scrolling together), or the preview
// only; Cmd+Shift+V (Ctrl+Shift+V) goes to the preview and back. Code
// blocks in the preview are highlighted and have a Copy button, and
// images by a relative path load from the server.

import (
	"io"
	"path"
	"strings"

	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/pkg/sftp"
)

// mdMode is what a Markdown tab shows.
type mdMode uint8

const (
	mdSplit       mdMode = iota // the editor and the preview
	mdEditorOnly                // the editor
	mdPreviewOnly               // the preview
)

// mdPreview is a Markdown tab's preview: its mode, the text at a version
// of the buffer, taken again only when the buffer changes, and where the
// two scrolled last frame, to scroll the other with the one moved.
type mdPreview struct {
	mode    mdMode
	back    mdMode // the mode Cmd+Shift+V goes back to
	version uint64
	text    string
	options markdown.Options
	scroll  ui.ScrollState
	edY     float64
	pvY     float32
}

// maxPreviewImage is the size of the largest image the preview reads.
const maxPreviewImage = 16 << 20

// isMarkdown tells whether st's text is Markdown.
func isMarkdown(st *editor.State) bool {
	if st == nil {
		return false
	}
	lang := st.Buffer.Language()
	return lang != nil && lang.Name == "Markdown"
}

// markdownOf is t's preview, made the first time in the mode chosen last.
func (a *App) markdownOf(t *editTab) *mdPreview {
	if t.md == nil {
		t.md = &mdPreview{mode: a.mdMode, back: mdSplit, version: ^uint64(0)}
	}
	return t.md
}

// setMarkdownMode shows t in mode, which tabs opened next start in.
func (a *App) setMarkdownMode(t *editTab, mode mdMode) {
	md := a.markdownOf(t)
	if mode == mdPreviewOnly && md.mode != mdPreviewOnly {
		md.back = md.mode
	}
	md.mode, a.mdMode = mode, mode
}

// revealMarkdownEditor brings the editor back for a command on it, as
// Find, when t shows the preview only.
func (a *App) revealMarkdownEditor(t *editTab) {
	if t != nil && t.md != nil && isMarkdown(t.code) && t.md.mode == mdPreviewOnly {
		a.setMarkdownMode(t, mdSplit)
	}
}

// markdownKeys goes to t's preview with Cmd+Shift+V (Ctrl+Shift+V), and
// back with it again. It tells whether the mode changed.
func (a *App) markdownKeys(c *ui.Context, t *editTab) bool {
	if t == nil || !isMarkdown(t.code) || !c.Shortcut(ui.Cmd|ui.Shift, ui.KeyV) {
		return false
	}
	md := a.markdownOf(t)
	if md.mode == mdPreviewOnly {
		a.setMarkdownMode(t, md.back)
	} else {
		a.setMarkdownMode(t, mdPreviewOnly)
	}
	return true
}

// markdownModes are the three toolbar buttons that choose what t shows,
// for a Markdown file. It tells whether one was clicked.
func (a *App) markdownModes(c *ui.Context, t *editTab) bool {
	if t == nil || !isMarkdown(t.code) {
		return false
	}
	md := a.markdownOf(t)
	clicked := false
	ui.Row(c.Key("md-modes")).Gap(1).Padding(1).Radius(6).Border(1, colors.line).Shrink(0).Children(func() {
		for _, m := range []struct {
			mode        mdMode
			icon, label string
		}{
			{mdEditorOnly, "pencil", locales.EditorMdEditorOnly()},
			{mdSplit, "columns-2", locales.EditorMdSplit()},
			{mdPreviewOnly, "eye", locales.EditorMdPreviewOnly(previewShortcut())},
		} {
			if widgets.ToggleIconButton(c, m.icon, m.label, md.mode == m.mode).Clicked() {
				a.setMarkdownMode(t, m.mode)
				clicked = true
			}
		}
	})
	return clicked
}

// previewShortcut names the key that goes to the preview.
func previewShortcut() string {
	if macOS {
		return "⇧⌘V"
	}
	return "Ctrl+Shift+V"
}

// codeWithPreview lays out t's editor, which code makes, and its preview
// as t's mode says, for a Markdown file; client reads the images the
// preview shows. It returns the element to focus: the editor, or the
// preview when it shows alone.
func (a *App) codeWithPreview(c *ui.Context, t *editTab, client *sftp.Client, code func() ui.Element) ui.Element {
	if !isMarkdown(t.code) {
		return code()
	}
	md := a.markdownOf(t)
	switch md.mode {
	case mdEditorOnly:
		return code()
	case mdPreviewOnly:
		return a.markdownPreview(c, t, client).Grow(1).FillWidth()
	}
	md.syncScroll(t.code)
	var view ui.Element
	ui.Row(c.Key("md-split")).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
		view = code().Basis(0).Grow(1).MinWidth(0)
		ui.Box(c).Width(1).Background(colors.line).Shrink(0)
		a.markdownPreview(c, t, client).Basis(0).Grow(1).MinWidth(0)
	})
	return view
}

// syncScroll scrolls the preview as far through its text as the editor
// is through its lines when the editor moved since the last frame, and
// the editor with the preview when the preview did.
func (md *mdPreview) syncScroll(st *editor.State) {
	edY := st.ScrollY()
	edMax := st.LineTop(st.Buffer.LineCount()) - st.ViewportHeight()
	switch {
	case edMax <= 0 || md.scroll.MaxY <= 0:
	case edY != md.edY:
		md.scroll.Y = float32(edY/edMax) * md.scroll.MaxY
	case md.scroll.Y != md.pvY:
		st.SetScrollY(float64(md.scroll.Y/md.scroll.MaxY) * edMax)
	}
	md.edY, md.pvY = st.ScrollY(), md.scroll.Y
}

// markdownPreview shows t's text as Markdown reads.
func (a *App) markdownPreview(c *ui.Context, t *editTab, client *sftp.Client) ui.Element {
	md := a.markdownOf(t)
	if v := t.code.Buffer.Version(); v != md.version {
		md.version, md.text = v, t.code.Buffer.String()
	}
	md.options.Theme = markdownTheme()
	md.options.OnLink = func(url string) {
		switch {
		case strings.HasPrefix(url, "#"):
			md.options.Anchor = url
			md.options.AnchorVersion++
		case strings.HasPrefix(url, "http://"), strings.HasPrefix(url, "https://"), strings.HasPrefix(url, "mailto:"):
			c.OpenURL(url)
		}
		// Other links are paths on the server, which open nothing here.
	}
	if md.options.LoadImage == nil && client != nil {
		md.options.LoadImage = remoteImages(client, path.Dir(t.path))
	}
	return ui.Scroll(c.Key("md-preview")).TrackScroll(&md.scroll).MinHeight(0).Background(theme.Background).
		Label(locales.EditorMarkdownPreview()).Children(func() {
		// As wide as reads well, in the middle of a wide window.
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(16, 24, 32, 24).Children(func() {
			markdown.View(c, md.text, &md.options).FillWidth().MinWidth(0).MaxWidth(880)
		})
	})
}

// remoteImages loads the images of a Markdown file in dir on the server:
// paths without a scheme, relative to dir or absolute.
func remoteImages(client *sftp.Client, dir string) func(url string) (ui.ImageSource, error) {
	return func(url string) (ui.ImageSource, error) {
		if strings.Contains(url, "://") || strings.HasPrefix(url, "data:") {
			return nil, errNoImage
		}
		p, _, _ := strings.Cut(url, "?")
		p, _, _ = strings.Cut(p, "#")
		if !path.IsAbs(p) {
			p = path.Join(dir, p)
		}
		f, err := client.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxPreviewImage+1))
		switch {
		case err != nil:
			return nil, err
		case len(data) > maxPreviewImage:
			return nil, errNoImage
		case strings.EqualFold(path.Ext(p), ".svg"):
			return ui.ParseSVG(data)
		}
		return ui.DecodeBitmap(data)
	}
}

var errNoImage = errNotImage{}

type errNotImage struct{}

func (errNotImage) Error() string { return "not an image the preview loads" }

// markdownThemes are the preview's looks on each theme: the window's,
// with the editor's font and colors for code.
var markdownThemes = [2]*markdown.Theme{newMarkdownTheme(lightTheme, codeThemes[0]), newMarkdownTheme(darkTheme, codeThemes[1])}

func newMarkdownTheme(t *ui.Theme, code *editor.Theme) *markdown.Theme {
	th := markdown.DefaultTheme(t)
	th.CodeFont, th.CodeColors = codeFont.Family, code
	return th
}

// markdownTheme is the preview's look in the window being built.
func markdownTheme() *markdown.Theme {
	if theme.Dark {
		return markdownThemes[1]
	}
	return markdownThemes[0]
}
