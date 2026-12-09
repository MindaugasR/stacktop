package ui

import (
	"testing"

	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func testTypes(id string) module.WidgetType {
	switch id {
	case "g1", "g2", "g3", "g4":
		return module.Gauge
	case "sp":
		return module.Sparkline
	case "t1", "t2":
		return module.Table
	case "l1":
		return module.LogStream
	}
	return module.Stat
}

func page(rows ...[]layout.Cell) layout.Page {
	p := layout.Page{Name: "p"}
	for _, r := range rows {
		p.Rows = append(p.Rows, layout.Row{Cells: r})
	}
	return p
}

func TestComputeGridCoversAreaWithoutOverlap(t *testing.T) {
	p := page(
		[]layout.Cell{cl("g1", 1), cl("g2", 1), cl("g3", 1), cl("g4", 1)},
		[]layout.Cell{cl("t1", 2), cl("sp", 1)},
		[]layout.Cell{cl("t2", 1), cl("l1", 1)},
	)
	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 40}, {200, 50}, {59, 20}, {40, 10}} {
		W, H := size[0], size[1]
		cells, stacked := computeGrid(p, testTypes, W, H)
		if stacked != (W < 100) {
			t.Errorf("%v: stacked=%v", size, stacked)
		}
		grid := make([][]string, H)
		for i := range grid {
			grid[i] = make([]string, W)
		}
		for _, c := range cells {
			if c.W <= 0 || c.H <= 0 || c.X < 0 || c.Y < 0 || c.X+c.W > W || c.Y+c.H > H {
				t.Fatalf("%v: cell %+v out of bounds", size, c)
			}
			for y := c.Y; y < c.Y+c.H; y++ {
				for x := c.X; x < c.X+c.W; x++ {
					if grid[y][x] != "" {
						t.Fatalf("%v: overlap at %d,%d (%s vs %s)", size, x, y, grid[y][x], c.ID)
					}
					grid[y][x] = c.ID
				}
			}
		}
		if len(cells) == 0 {
			t.Errorf("%v: nothing placed", size)
		}
	}
}

func TestGridWideLayoutKeepsRowsAndWeights(t *testing.T) {
	p := page([]layout.Cell{cl("g1", 1), cl("g2", 1)}, []layout.Cell{cl("t1", 2), cl("sp", 1)})
	cells, stacked := computeGrid(p, testTypes, 120, 30)
	if stacked {
		t.Fatal("must not stack at 120")
	}
	byID := map[string]placed{}
	for _, c := range cells {
		byID[c.ID] = c
	}
	if byID["g1"].Y != 0 || byID["g1"].H != 4 || byID["g2"].X != 60 {
		t.Errorf("gauge row: %+v %+v", byID["g1"], byID["g2"])
	}
	if byID["t1"].W != 80 || byID["sp"].W != 40 || byID["t1"].Y != 4 || byID["t1"].H != 26 {
		t.Errorf("weights: %+v %+v", byID["t1"], byID["sp"])
	}
}

func TestGridStacksBelow100(t *testing.T) {
	p := page([]layout.Cell{cl("g1", 1), cl("g2", 1)}, []layout.Cell{cl("sp", 1), cl("t1", 1)})
	cells, stacked := computeGrid(p, testTypes, 80, 40)
	if !stacked || len(cells) != 4 {
		t.Fatalf("stacked=%v cells=%d", stacked, len(cells))
	}
	y := 0
	for _, c := range cells {
		if c.X != 0 || c.W != 80 || c.Y != y {
			t.Errorf("not a single column: %+v", c)
		}
		y += c.H
	}
	if cells[2].ID != "sp" || cells[2].H != 3 { // sparkline collapsed to a one-line summary
		t.Errorf("sparkline %+v", cells[2])
	}
}

func TestDistribute(t *testing.T) {
	got := distribute([]int{4, 5, 5}, []bool{false, true, true}, 30)
	if got[0] != 4 || got[1]+got[2] != 26 {
		t.Errorf("%v", got)
	}
	// not enough room: tallest shrink, then rows drop
	got = distribute([]int{4, 5, 5}, []bool{false, true, true}, 9)
	sum := 0
	for _, x := range got {
		sum += x
	}
	if sum > 9 {
		t.Errorf("overflow %v", got)
	}
	// only fixed rows: leftover is spread
	got = distribute([]int{4, 4}, []bool{false, false}, 11)
	if got[0]+got[1] != 11 {
		t.Errorf("%v", got)
	}
	if len(distribute(nil, nil, 10)) != 0 {
		t.Error("empty")
	}
}

func TestSplitWidthsAddsUp(t *testing.T) {
	for total := 10; total < 220; total += 7 {
		for _, w := range [][]int{{1}, {1, 1, 1}, {2, 1}, {3, 1, 1, 2}} {
			sum := 0
			for _, x := range splitWidths(total, w) {
				sum += x
			}
			if sum != total {
				t.Errorf("total %d weights %v -> %d", total, w, sum)
			}
		}
	}
}

func cl(id string, w int) layout.Cell { return layout.Cell{WidgetID: id, Weight: w} }
