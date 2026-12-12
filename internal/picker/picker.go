// Package picker presents ranked directories on the controlling terminal.
package picker

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
	"github.com/tombell/dragoon/internal/search"
)

var ErrCancel = errors.New("cancelled")

// Edit applies a key to the selected path and returns a fresh snapshot.
type Edit func(key tcell.Key, path string) ([]search.Result, error)

type model struct {
	rows        []search.Result
	visible     []int
	filter      string
	cursor, top int
}

func (m *model) apply() {
	m.visible = m.visible[:0]
	terms := strings.Fields(strings.ToLower(m.filter))
outer:
	for i, r := range m.rows {
		path := strings.ToLower(r.Path)
		for _, word := range terms {
			if !strings.Contains(path, word) {
				continue outer
			}
		}
		m.visible = append(m.visible, i)
	}
	m.cursor, m.top = 0, 0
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
	if len(m.visible) == 0 && height > 0 {
		s.PutStr(0, 2, "  No matches")
	}
	hint := "↑↓ move   Enter jump   Esc cancel"
	if editing {
		hint = "^W +1   ^S -1   ^D remove   ^R reload   Esc done"
	}
	if h > 2 {
		s.PutStrStyled(0, h-1, hint, base.Dim(true))
	}
	s.Show()
}

func Run(rows []search.Result, edit Edit) (search.Result, error) {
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
	m := model{rows: rows}
	m.apply()
	for {
		m.draw(s, edit != nil)
		select {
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
	}
}
