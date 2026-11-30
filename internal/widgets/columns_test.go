package widgets

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestHeadRow drags the borders between the header cells as splitters: a
// border follows the pointer, the two columns beside it change, and no
// other column moves; neither press clicks the header, which sorts.
func TestHeadRow(t *testing.T) {
	widths := ColumnWidths{}
	ids := []string{"name", "size", "date", "mode"}
	defs := []float32{0, 100, 0, 80}
	cells := make([]ui.Rect, len(ids))
	clicks := 0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().Gap(10).Padding(0, 20).Children(func() {
			heads := NewHeadRow(widths, "name", 1, 40)
			for k, id := range ids {
				h := heads.Head(c, id, defs[k], func() { ui.Text(c, id) })
				if id == "size" && h.Clicked() {
					clicks++
				}
				cells[k] = h.Bounds()
			}
			heads.End()
		})
	}, 600, 100)
	tt.Frame()
	near := func(got, want float32) bool { return math.Abs(float64(got-want)) < 0.5 }
	// 600 less the padding and the gaps leaves 530: the fixed columns take
	// 180, the name and the date share the rest.
	if !near(cells[0].W, 175) || !near(cells[1].W, 100) || !near(cells[2].W, 175) || !near(cells[3].W, 80) {
		t.Fatalf("default widths %v", cells)
	}
	// drag drags the border before cell k by dx.
	drag := func(k int, dx float32) {
		x, y := cells[k].X-5, cells[k].Y+cells[k].H/2
		tt.Press(x, y)
		tt.Frame()
		tt.Move(x+dx, y)
		tt.Frame()
		tt.Release(x+dx, y)
		tt.Frame()
		tt.Frame()
	}
	check := func(step string, want ...float32) {
		t.Helper()
		var sum float32
		for k, w := range want {
			if !near(cells[k].W, w) {
				t.Fatalf("%s: widths %.1f, %.1f, %.1f, %.1f, want %v", step, cells[0].W, cells[1].W, cells[2].W, cells[3].W, want)
			}
			sum += cells[k].W
		}
		if !near(sum, 530) {
			t.Fatalf("%s: the columns take %v, want the row's 530", step, sum)
		}
	}

	// The border between the size and the date: the size gains what the
	// date loses, the name before them keeps its width.
	border := cells[2].X
	drag(2, 40)
	check("size|date +40", 175, 140, 135, 80)
	if !near(cells[2].X, border+40) {
		t.Fatalf("border at %v, want it under the pointer at %v", cells[2].X, border+40)
	}
	// The border after the name, which takes the room left: the size
	// gains what the name loses.
	drag(1, -30)
	check("name|size -30", 145, 170, 135, 80)
	// No column narrower than the least.
	drag(2, 500)
	check("size|date +500", 145, 265, 40, 80)
	if clicks != 0 {
		t.Fatalf("dragging a border clicked the header %d times", clicks)
	}
	// A double click on the border after the name gives the size its
	// default back, the name taking the room.
	x, y := cells[1].X-5, cells[1].Y+cells[1].H/2
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	tt.Frame()
	tt.Frame()
	check("reset size", 310, 100, 40, 80)
	if err := tt.Click("size"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("a click on the title clicked the header %d times, want 1", clicks)
	}
}
