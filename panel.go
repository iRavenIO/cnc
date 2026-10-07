package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// One of the two panes: a directory listing, Norton Commander style.

type panel struct {
	loc     Location
	all     []Entry
	shown   []Entry // after the filter
	cursor  int
	top     int
	marked  map[string]bool
	filter  string
	err     string
	loading bool
	synced  bool   // this directory is half of a sync pair
	linkTo  string // this local folder is kept in the cloud, here
}

func newPanel(loc Location) *panel { return &panel{loc: loc, marked: map[string]bool{}} }

func (p *panel) setEntries(es []Entry) {
	p.all = es
	p.applyFilter()
}

func (p *panel) applyFilter() {
	cur := p.current().Name
	p.shown = p.shown[:0]
	for _, e := range p.all {
		if p.filter == "" || strings.Contains(strings.ToLower(e.Name), strings.ToLower(p.filter)) {
			p.shown = append(p.shown, e)
		}
	}
	p.cursor = 0
	for i, e := range p.shown {
		if e.Name == cur {
			p.cursor = i
		}
	}
}

func (p *panel) current() Entry {
	if p.cursor >= 0 && p.cursor < len(p.shown) {
		return p.shown[p.cursor]
	}
	return Entry{}
}

func (p *panel) move(d int) {
	p.cursor += d
	if p.cursor >= len(p.shown) {
		p.cursor = len(p.shown) - 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
}

func (p *panel) selectName(name string) {
	for i, e := range p.shown {
		if e.Name == name {
			p.cursor = i
			return
		}
	}
}

// targets is what an operation acts on: the marked entries, or the one
// under the cursor.
func (p *panel) targets() []Entry {
	var out []Entry
	for _, e := range p.all {
		if p.marked[e.Name] {
			out = append(out, e)
		}
	}
	if len(out) == 0 && p.current().Name != "" {
		out = append(out, p.current())
	}
	return out
}

func (p *panel) view(m *model, w, h int, active bool) string {
	s := m.s
	innerW, rows := w-2, h-2
	border := lipgloss.Color(m.th.Muted)
	if active {
		border = lipgloss.Color(m.th.Accent)
	}

	nameW := innerW - 27 // icon 2, size 10, mark 1, gap 1, date 12, cursor 1
	if nameW < 8 {
		nameW = 8
	}
	p.cursor = max(0, min(p.cursor, len(p.shown)-1))
	if p.cursor < p.top {
		p.top = p.cursor
	}
	if p.cursor >= p.top+rows {
		p.top = p.cursor - rows + 1
	}
	p.top = max(0, p.top)
	var lines []string
	switch {
	case p.loading:
		lines = append(lines, s.dim.Render(" loading…"))
	case p.err != "":
		lines = append(lines, s.red.Render(" "+ansi.Truncate(p.err, innerW-2, "…")))
	case len(p.shown) == 0:
		msg := " empty"
		if p.filter != "" {
			msg = " nothing matches “" + p.filter + "”"
		}
		lines = append(lines, s.dim.Render(msg))
	}
	for i := p.top; i < len(p.shown) && len(lines) < rows; i++ {
		e := p.shown[i]
		icon, nameSt := "\U000F0214 ", s.fg // file
		if e.Dir {
			icon, nameSt = "\U000F024B ", s.accent
		}
		size := humanSize(e.Size)
		if e.Dir {
			size = "<DIR>"
		}
		mark := " "
		if (!p.loc.Local() || e.InCloud) && !e.Dir {
			mark = s.dim.Render("☁")
			if e.Cached {
				mark = s.green.Render("✓")
			}
		}
		if p.marked[e.Name] {
			nameSt = s.yellow.Bold(true)
			icon = "◆ "
		}
		name := ansi.Truncate(e.Name, nameW-1, "…")
		date := e.ModTime.Format("02 Jan 15:04")
		if e.ModTime.Before(time.Now().AddDate(-1, 0, 0)) {
			date = e.ModTime.Format("02 Jan  2006")
		}
		row := nameSt.Render(icon+name) + strings.Repeat(" ", max(0, nameW-ansi.StringWidth(name))) +
			s.dim.Render(fmt.Sprintf("%9s ", size)) + mark + s.dim.Render(" "+date)
		if i == p.cursor && active {
			row = s.sel.Render(ansi.Strip(fmt.Sprintf("%s%s%s%9s %s %s", icon, name,
				strings.Repeat(" ", max(0, nameW-ansi.StringWidth(name))), size, ansi.Strip(mark), date)))
		} else if i == p.cursor {
			row = s.bold.Render("›") + ansi.Truncate(row, innerW-1, "")
		}
		lines = append(lines, padRight(row, innerW))
	}
	for len(lines) < rows {
		lines = append(lines, strings.Repeat(" ", innerW))
	}

	title := " " + p.loc.String() + " "
	if p.synced {
		title += "⇅ "
	}
	if p.linkTo != "" {
		title += "↗ " + p.linkTo + " "
	}
	if p.filter != "" {
		title += "/" + p.filter + " "
	}
	if n := len(p.marked); n > 0 {
		title += fmt.Sprintf("· %d marked ", n)
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).
		Width(innerW).Height(rows).Render(strings.Join(lines, "\n"))
	return spliceTitle(box, title, m, active)
}

func padRight(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return ansi.Truncate(s, w, "")
}

// spliceTitle writes the title into the top border, like Norton Commander.
func spliceTitle(box, title string, m *model, active bool) string {
	lines := strings.Split(box, "\n")
	if len(lines) == 0 {
		return box
	}
	w := ansi.StringWidth(lines[0])
	title = ansi.Truncate(title, w-4, "…")
	bc, tc := m.th.Muted, m.th.Dim
	if active {
		bc, tc = m.th.Accent, m.th.Accent
	}
	b := lipgloss.NewStyle().Foreground(lipgloss.Color(bc))
	t := lipgloss.NewStyle().Foreground(lipgloss.Color(tc)).Bold(active)
	rest := w - 3 - ansi.StringWidth(title)
	lines[0] = b.Render("╭─") + t.Render(title) + b.Render(strings.Repeat("─", max(0, rest))+"╮")
	return strings.Join(lines, "\n")
}
