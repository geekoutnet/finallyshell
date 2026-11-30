package widgets

import "github.com/egoist/mygo/ui"

// ColumnWidths are the widths the user gave the columns of a table built
// by hand, by column ID, for as long as the app runs. ui.Table keeps its
// own; this is for tables of rows the views lay out themselves.
type ColumnWidths map[string]float32

// Width is the width of column id: the user's, or def.
func (w ColumnWidths) Width(id string, def float32) float32 {
	if v, ok := w[id]; ok {
		return v
	}
	return def
}

// Size makes cell as wide as column id: the user's width, or def, or for
// a def of 0 a share of the room the other columns leave.
func (w ColumnWidths) Size(cell ui.Element, id string, def float32) ui.Element {
	if v := w.Width(id, def); v > 0 {
		return cell.Width(v).Shrink(0)
	}
	return cell.Grow(1).Basis(0).MinWidth(0)
}

// HeadRow builds, in order, the header cells of a table whose rows the
// views lay out themselves, the rows' cells taking their widths from the
// same ColumnWidths with Size. A grip on the border between two header
// cells moves that border with the pointer, as a splitter does: the
// column before it gains what the one after it loses, down to least, and
// no other column moves. A double click there gives the column before it,
// or the one after when that is fill, its default back.
//
// fill names the column that takes the room the others leave, growing at
// grow; it is the one that follows the window. The first drag gives the
// other columns sharing that room the widths they have then, for nothing
// but the two columns of the border to change. With no fill among the
// heads, a cell after them in the row takes that room.
//
// Call End after the last head, before the rows are built.
type HeadRow struct {
	widths ColumnWidths
	fill   string
	grow   float32
	least  float32
	heads  []columnHead
	// at is the head after the border dragged in this frame, or 0.
	at    int
	dx    float32
	reset bool
}

type columnHead struct {
	id  string
	def float32
	// bounds are the cell's, as laid out in the last frame.
	bounds ui.Rect
}

// NewHeadRow starts the header cells of a table with widths, which must
// not be nil.
func NewHeadRow(widths ColumnWidths, fill string, grow, least float32) *HeadRow {
	return &HeadRow{widths: widths, fill: fill, grow: grow, least: max(least, 16)}
}

// Head is the header cell of column id, sized as Size does with def, or
// growing at the row's grow for fill, content building what it shows. Ask
// Clicked on what it returns, for a header that sorts.
func (r *HeadRow) Head(c *ui.Context, id string, def float32, content func()) ui.Element {
	cell := ui.Row(c.Key("head:" + id)).AlignItems(ui.Center)
	if id == r.fill {
		cell = cell.Grow(r.grow).Basis(0).MinWidth(0)
	} else {
		cell = r.widths.Size(cell, id, def)
	}
	k := len(r.heads)
	r.heads = append(r.heads, columnHead{id: id, def: def, bounds: cell.Bounds()})
	cell.Children(func() {
		content()
		if k == 0 {
			return
		}
		if dx, reset := grip(c, id); reset {
			r.at, r.reset = k, true
		} else if dx != 0 {
			r.at, r.dx = k, dx
		}
	})
	return cell
}

// End moves the border dragged in this frame, if any.
func (r *HeadRow) End() {
	if r.at == 0 {
		return
	}
	a, b := r.heads[r.at-1], r.heads[r.at]
	if r.reset {
		id := a.id
		if id == r.fill {
			id = b.id
		}
		delete(r.widths, id)
		return
	}
	width := func(h columnHead) float32 {
		if v := r.widths.Width(h.id, h.def); v > 0 && h.id != r.fill {
			return v
		}
		return h.bounds.W
	}
	va, vb := width(a), width(b)
	// The columns sharing the room with fill keep the widths they have,
	// for the room fill takes not to change.
	for _, h := range r.heads {
		if h.id != r.fill && r.widths.Width(h.id, h.def) <= 0 {
			r.widths[h.id] = h.bounds.W
		}
	}
	dx := min(max(r.dx, min(r.least-va, 0)), max(vb-r.least, 0))
	if a.id != r.fill {
		r.widths[a.id] = va + dx
	}
	if b.id != r.fill {
		r.widths[b.id] = vb - dx
	}
}

// grip is the grip on the border before a header cell, built in it, over
// the gap between the cells: how far it was dragged in this frame, and
// whether it was double-clicked.
func grip(c *ui.Context, id string) (dx float32, reset bool) {
	t := c.Theme()
	g := ui.Box(c.Key("grip:" + id)).Absolute().Top(0).Bottom(0).Start(-9).Width(12).Cursor(ui.CursorResizeEW).Role(ui.RoleNone)
	if g.DoubleClicked() {
		reset = true
	} else if d, _, held := g.Dragged(); held {
		dx = d
	}
	g.Draw(func(p *ui.Painter, r ui.Rect) {
		color := t.Border
		if g.Hovered() || g.Pressed() {
			color = t.Accent
		}
		p.Fill(ui.Rect{X: r.X + r.W/2 - 0.5, Y: r.Y + r.H/4, W: 1, H: r.H / 2}, color, 0)
	})
	return dx, reset
}
