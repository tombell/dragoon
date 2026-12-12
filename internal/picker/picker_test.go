package picker

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
	"github.com/tombell/dragoon/internal/search"
)

func TestFilterAndSelection(t *testing.T) {
	m := model{rows: []search.Result{{Path: "/work/api"}, {Path: "/play/Api"}}}
	m.apply()
	press := func(key tcell.Key) { m.handle(tcell.NewEventKey(key, 0, tcell.ModNone)) }
	press(tcell.KeyUp)
	if m.selected().Path != "/play/Api" {
		t.Fatal("up should wrap")
	}
	m.refresh([]search.Result{m.rows[1], m.rows[0]})
	if m.cursor != 0 {
		t.Fatal("refresh lost selected path")
	}
	for _, r := range "api WORKx" {
		m.handle(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
	}
	press(tcell.KeyTab)
	if len(m.visible) != 0 {
		t.Fatal("expected empty view")
	}
	press(tcell.KeyBackspace2)
	if len(m.visible) != 1 || m.selected().Path != "/work/api" {
		t.Fatal("backspace did not restore match")
	}
	press(tcell.KeyCtrlU)
	if len(m.visible) != 2 || m.selected().Path != "/play/Api" {
		t.Fatal("reset lost ordering")
	}
}

func TestSmallScreen(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	path := "/a/very/long/directory/\x1b[31m日本語"
	m := model{rows: []search.Result{{Path: path}}}
	m.apply()
	for _, size := range [][2]int{{1, 1}, {6, 4}, {60, 10}} {
		screen.SetSize(size[0], size[1])
		m.draw(screen, false)
		if m.selected().Path != path {
			t.Fatal("display changed selection")
		}
	}
	if got := tail(path, 7); got != "…日本語" || uniseg.StringWidth(got) != 7 {
		t.Fatalf("clipping: %q", got)
	}
}
