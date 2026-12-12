// Package picker presents ranked directories on the controlling terminal.
package picker

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
	"github.com/tombell/dragoon/internal/search"
)

var ErrCancel = errors.New("cancelled")
var errNoMatch = errors.New("no match found")

const frameInterval = 16 * time.Millisecond

// Edit applies a key to the selected path and returns a fresh snapshot.
type Edit func(key tcell.Key, path string) ([]search.Result, error)

type model struct {
	rows        []search.Result
	visible     []int
	filter      string
	cursor, top int
	more        <-chan search.Result
}

func (m *model) apply() {
	m.visible = m.visible[:0]
	m.cursor, m.top = 0, 0
	m.filterFrom(0)
}

// New rows are always ranked below the existing rows. Only filter the new
// suffix so a batch cannot reset the user's selection or scroll position.
func (m *model) filterFrom(start int) {
	terms := strings.Fields(strings.ToLower(m.filter))
outer:
	for i := start; i < len(m.rows); i++ {
		if len(terms) > 0 {
			path := strings.ToLower(m.rows[i].Path)
			for _, word := range terms {
				if !strings.Contains(path, word) {
					continue outer
				}
			}
		}
		m.visible = append(m.visible, i)
	}
}

func (m *model) selected() search.Result {
	if len(m.visible) == 0 {
		return search.Result{}
	}
	return m.rows[m.visible[m.cursor]]
}

func (m *model) handle(key *tcell.EventKey) {
	switch key.Key() {
	case tcell.KeyDown, tcell.KeyTab:
		if len(m.visible) > 0 {
			m.cursor = (m.cursor + 1) % len(m.visible)
		}
		return
	case tcell.KeyUp, tcell.KeyBacktab:
		if n := len(m.visible); n > 0 {
			m.cursor = (m.cursor + n - 1) % n
		}
		return
	case tcell.KeyCtrlU:
		m.filter = ""
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		_, size := utf8.DecodeLastRuneInString(m.filter)
		m.filter = m.filter[:len(m.filter)-size]
	case tcell.KeyRune:
		if !unicode.IsControl(key.Rune()) {
			m.filter += string(key.Rune())
		}
	default:
		return
	}
	m.apply()
}

func (m *model) refresh(rows []search.Result) {
	path, pos := m.selected().Path, m.cursor
	m.rows = rows
	m.apply()
	if len(m.visible) > 0 {
		m.cursor = min(pos, len(m.visible)-1)
	}
	for i, row := range m.visible {
		if rows[row].Path == path {
			m.cursor = i
			break
		}
	}
}

// Clip from the left without splitting a grapheme or emitting control codes.
func tail(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '�'
		}
		return r
	}, text)
	w := uniseg.StringWidth(text)
	if w <= width {
		return text
	}
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		w -= g.Width()
		if w < width {
			_, end := g.Positions()
			return "…" + text[end:]
		}
	}
	return ""
}

func (m *model) draw(s tcell.Screen, editing bool) {
	s.Clear()
	w, h := s.Size()
	if w < 1 || h < 1 {
		return
	}
	base := tcell.StyleDefault
	accent := base.Foreground(tcell.ColorAqua).Bold(true)
	title := fmt.Sprintf("dragoon  %d/%d", len(m.visible), len(m.rows))
	if m.more != nil {
		title += "  loading…"
	}
	s.PutStrStyled(0, 0, title, accent)
	prompt := "› " + tail(m.filter, w-3)
	if h > 1 {
		s.PutStr(0, 1, prompt)
		s.ShowCursor(min(w-1, uniseg.StringWidth(prompt)), 1)
	}
	height := max(0, h-3)
	m.top = max(0, min(m.top, m.cursor), m.cursor-height+1)
	for i := m.top; i < min(m.top+height, len(m.visible)); i++ {
		r := m.rows[m.visible[i]]
		style := base
		prefix := "  "
		if i == m.cursor {
			style = base.Reverse(true)
			prefix = "› "
		}
		if w >= 24 {
			prefix += fmt.Sprintf("%7.1f  ", r.Score)
		}
		s.PutStrStyled(0, i-m.top+2, prefix+tail(r.Path, w-uniseg.StringWidth(prefix)), style)
	}
	if len(m.visible) == 0 && height > 0 && m.more == nil {
		s.PutStr(0, 2, "  No matches")
	}
	hint := "↑↓ move   Enter jump   Esc cancel"
	if editing {
		hint = "^W +1   ^S -1   ^D remove   ^R reload   Esc done"
	} else if len(m.visible) == 0 {
		hint = "Esc cancel"
	}
	if h > 2 {
		s.PutStrStyled(0, h-1, hint, base.Dim(true))
	}
	s.Show()
}

// Pick waits briefly for a usable path so ordinary misses need no terminal.
// A stalled mount must still allow the user to open the picker and cancel.
func Pick(results <-chan search.Result) (search.Result, error) {
	m := model{more: results}
	select {
	case first, ok := <-results:
		if !ok {
			return search.Result{}, errNoMatch
		}
		m.rows = append(m.rows, first)
	case <-time.After(2 * frameInterval):
	}
	return m.run(nil)
}

func RunEditor(rows []search.Result, edit Edit) error {
	m := model{rows: rows}
	_, err := m.run(edit)
	return err
}

// Take a bounded batch without waiting for another filesystem lookup.
func (m *model) drain() {
	for range cap(m.more) + 1 {
		select {
		case row, ok := <-m.more:
			if !ok {
				m.more = nil
				return
			}
			m.rows = append(m.rows, row)
		default:
			return
		}
	}
}

func (m *model) run(edit Edit) (search.Result, error) {
	tty, err := tcell.NewDevTty()
	if err != nil {
		return search.Result{}, fmt.Errorf("open controlling terminal: %w", err)
	}
	s, err := tcell.NewTerminfoScreenFromTty(tty)
	if err != nil {
		tty.Close()
		return search.Result{}, err
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := s.Init(); err != nil {
		tty.Close()
		return search.Result{}, err
	}
	defer s.Fini()
	events := make(chan tcell.Event)
	quit := make(chan struct{})
	defer close(quit)
	go s.ChannelEvents(events, quit)
	return m.loop(s, events, signals, edit)
}

func (m *model) loop(s tcell.Screen, events <-chan tcell.Event, signals <-chan os.Signal, edit Edit) (search.Result, error) {
	// Include results that arrived while the terminal was initializing.
	m.drain()
	m.apply()
	var redraw <-chan time.Time
	for {
		if edit == nil && m.more == nil && len(m.rows) == 0 {
			return search.Result{}, errNoMatch
		}
		if redraw == nil {
			m.draw(s, edit != nil)
		}
		select {
		case row, ok := <-m.more:
			if !ok {
				m.more = nil
				break
			}
			start := len(m.rows)
			hadMatch := len(m.visible) > 0
			m.rows = append(m.rows, row)
			m.drain()
			m.filterFrom(start)
			// Draw the first match and completion immediately. Coalesce other
			// updates without delaying keyboard input or restarting the timer.
			if m.more != nil && (hadMatch || len(m.visible) == 0) {
				if redraw == nil {
					redraw = time.After(frameInterval)
				}
				continue
			}
		case <-redraw:
		case <-signals:
			return search.Result{}, ErrCancel
		case event := <-events:
			switch key := event.(type) {
			case nil:
				return search.Result{}, ErrCancel
			case *tcell.EventError:
				return search.Result{}, key
			case *tcell.EventKey:
				switch key.Key() {
				case tcell.KeyEsc, tcell.KeyCtrlC:
					if edit != nil && key.Key() == tcell.KeyEsc {
						return search.Result{}, nil
					}
					return search.Result{}, ErrCancel
				case tcell.KeyEnter:
					if edit == nil && len(m.visible) > 0 {
						return m.selected(), nil
					}
				case tcell.KeyCtrlR, tcell.KeyCtrlW, tcell.KeyCtrlS, tcell.KeyCtrlD:
					if edit == nil || (key.Key() != tcell.KeyCtrlR && len(m.visible) == 0) {
						continue
					}
					updated, err := edit(key.Key(), m.selected().Path)
					if err != nil {
						return search.Result{}, err
					}
					m.refresh(updated)
				default:
					m.handle(key)
				}
			}
		}
		redraw = nil
	}
}
