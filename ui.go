package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The screen: two panes side by side (Norton Commander), driven by
// function keys or by Vim keys, with a status line and a key bar.

type mode int

const (
	modeNormal mode = iota
	modeCommand
	modeFilter
	modeInput   // asks for a name (mkdir, rename)
	modeConfirm // y/n
	modeDrives  // picking a disk or cloud for a pane
)

type job struct {
	id        int64
	verb      string // "copy", "move", "delete", "rename"
	desc      string
	stats     Stats
	done      bool
	cancelled bool
	err       string
	at        time.Time
	pair      *SyncPair // for sync jobs: recorded when it finishes
}

type model struct {
	rc     *RC
	th     Theme
	s      styles
	w, h   int
	panes  [2]*panel
	active int
	mode   mode
	input  textinput.Model
	// what to do with the answer in modeInput / modeConfirm
	onInput   func(string) tea.Cmd
	question  string
	onConfirm func() tea.Cmd
	pending   string // first key of gg, yy, dd
	jobs      []*job
	flash     string
	flashAt   time.Time
	drives    []string
	driveSel  int
	help      bool
	progress  bool // the progress window is open (Esc/c cancels, b hides it)
	types     map[string]string
}

type (
	listedMsg struct {
		pane    int
		loc     Location
		entries []Entry
		err     error
	}
	tickMsg  time.Time
	doneMsg  struct{ err error }
	errMsg   struct{ err error }
	flashMsg string
)

func newModel(rc *RC, left, right Location) model {
	th := loadTheme()
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 4096
	m := model{rc: rc, th: th, s: newStyles(th), input: in}
	m.panes[0], m.panes[1] = newPanel(left), newPanel(right)
	return m
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.load(0), m.load(1), tick()}
	for _, r := range m.rc.Remotes() {
		if r == "icloud" {
			if age, ok := LoginAge(r); ok && age > 25*24*time.Hour {
				cmds = append(cmds, func() tea.Msg {
					return flashMsg(fmt.Sprintf("iCloud login is %d days old: Apple asks again at 30, run `cnc login`", int(age.Hours()/24)))
				})
			}
		}
	}
	return tea.Batch(cmds...)
}

func tick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// load lists a pane's directory in the background.
func (m *model) load(i int) tea.Cmd {
	p := m.panes[i]
	p.loading, p.err = true, ""
	loc, rc := p.loc, m.rc
	pairs := LoadPairs()
	p.synced = FindPair(pairs, loc, Location{}) >= 0
	return func() tea.Msg {
		es, err := List(rc, loc)
		return listedMsg{i, loc, es, err}
	}
}

func (m *model) reloadAll() tea.Cmd { return tea.Batch(m.load(0), m.load(1)) }

func (m *model) say(text string) { m.flash, m.flashAt = text, time.Now() }

func (m *model) pane() *panel  { return m.panes[m.active] }
func (m *model) other() *panel { return m.panes[1-m.active] }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case listedMsg:
		p := m.panes[msg.pane]
		if p.loc != msg.loc {
			return m, nil // the pane moved on meanwhile
		}
		p.loading = false
		if msg.err != nil {
			p.err = msg.err.Error()
			p.setEntries(nil)
			return m, nil
		}
		p.setEntries(msg.entries)
		return m, nil
	case tickMsg:
		changed := false
		for _, j := range m.jobs {
			if j.done {
				continue
			}
			st, stats, err := m.rc.Job(j.id)
			j.stats = stats
			if err != nil || st.Finished {
				j.done, j.at = true, time.Now()
				if j.pair != nil && !j.cancelled {
					var e error
					if err != nil {
						e = err
					} else if !st.Success {
						e = fmt.Errorf("%s", st.Error)
					}
					MarkSynced(j.pair.Path1, j.pair.Path2, e)
				}
				switch {
				case j.cancelled:
				case err != nil:
					j.err = err.Error()
				case !st.Success:
					j.err = st.Error
				}
				changed = true
			}
		}
		// Forget finished jobs after a few seconds.
		keep := m.jobs[:0]
		for _, j := range m.jobs {
			if !j.done || time.Since(j.at) < 4*time.Second || j.err != "" && time.Since(j.at) < 15*time.Second {
				keep = append(keep, j)
			}
		}
		m.jobs = keep
		if m.running() == 0 {
			m.progress = false
		}
		if m.flash != "" && time.Since(m.flashAt) > 6*time.Second {
			m.flash = ""
		}
		if changed {
			return m, tea.Batch(tick(), m.reloadAll())
		}
		return m, tick()
	case doneMsg:
		if msg.err != nil {
			m.say("error: " + msg.err.Error())
		}
		return m, m.reloadAll()
	case errMsg:
		m.say("error: " + msg.err.Error())
		return m, nil
	case flashMsg:
		m.say(string(msg))
		return m, nil
	case selectMsg:
		m.panes[msg.pane].selectName(msg.name)
		return m, nil
	case execMsg:
		parts := strings.Fields(msg.prog)
		cmd := exec.Command(parts[0], append(parts[1:], msg.path)...)
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return doneMsg{err} })
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

// ---------- keys ----------

func (m model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.help {
		m.help = false
		return m, nil
	}
	if m.progress && m.mode == modeNormal {
		switch key {
		case "esc", "c", "f10":
			m.question = "Cancel " + m.progressTitle() + "? Files already done stay done."
			m.mode = modeConfirm
			m.onConfirm = func() tea.Cmd {
				for _, j := range m.jobs {
					if !j.done {
						j.cancelled = true
						m.rc.Stop(j.id)
					}
				}
				m.progress = false
				m.say("cancelled")
				return nil
			}
		case "b", "enter", " ":
			m.progress = false
			m.say("still working in the background · P shows the progress again")
		}
		return m, nil
	}
	switch m.mode {
	case modeConfirm:
		m.mode = modeNormal
		if key == "y" || key == "Y" || key == "enter" {
			return m, m.onConfirm()
		}
		m.say("cancelled")
		return m, nil
	case modeCommand, modeFilter, modeInput:
		return m.promptKey(k)
	case modeDrives:
		switch key {
		case "j", "down":
			m.driveSel = min(len(m.drives)-1, m.driveSel+1)
		case "k", "up":
			m.driveSel = max(0, m.driveSel-1)
		case "enter", "l":
			m.mode = modeNormal
			if m.drives[m.driveSel] == "+" {
				return m, tea.ExecProcess(loginCommand(), func(error) tea.Msg { return flashMsg("press D to open the new cloud") })
			}
			return m, m.openDrive(m.drives[m.driveSel])
		case "esc", "q", "h":
			m.mode = modeNormal
		}
		return m, nil
	}

	p := m.pane()
	if m.pending != "" {
		first := m.pending
		m.pending = ""
		switch first + key {
		case "gg":
			p.cursor = 0
			return m, nil
		case "yy":
			return m, m.copyMarked()
		case "dd":
			return m, m.deleteMarked()
		}
	}
	rows := max(1, m.h-6)
	switch key {
	case "j", "down":
		p.move(1)
	case "k", "up":
		p.move(-1)
	case "G", "end":
		p.cursor = len(p.shown) - 1
	case "home":
		p.cursor = 0
	case "ctrl+d", "pgdown":
		p.move(rows / 2)
	case "ctrl+u", "pgup":
		p.move(-rows / 2)
	case "g", "y", "d":
		m.pending = key
	case "h", "left", "backspace":
		return m, m.goUp(m.active)
	case "l", "right", "enter":
		return m, m.enter()
	case "tab", "shift+tab":
		m.active = 1 - m.active
	case " ", "insert":
		if e := p.current(); e.Name != "" {
			if p.marked[e.Name] {
				delete(p.marked, e.Name)
			} else {
				p.marked[e.Name] = true
			}
			p.move(1)
		}
	case "*":
		for _, e := range p.shown {
			if p.marked[e.Name] {
				delete(p.marked, e.Name)
			} else {
				p.marked[e.Name] = true
			}
		}
	case "esc":
		p.marked = map[string]bool{}
		if p.filter != "" {
			p.filter = ""
			p.applyFilter()
		}
	case "/":
		m.startPrompt(modeFilter, "/", p.filter, nil)
	case ":":
		m.startPrompt(modeCommand, ":", "", nil)
	case "?", "f1":
		m.help = true
	case "=":
		m.other().loc = p.loc
		return m, m.load(1 - m.active)
	case "ctrl+r":
		return m, m.reloadAll()
	case "P":
		if m.running() > 0 {
			m.progress = true
		}
	case "D", "alt+1", "alt+2":
		if key == "alt+1" {
			m.active = 0
		} else if key == "alt+2" {
			m.active = 1
		}
		m.drives = append(append([]string{"local"}, m.rc.Remotes()...), "+")
		m.types = m.rc.Types()
		m.driveSel = 0
		m.mode = modeDrives
	case "f3", "v":
		return m, m.openWith(pager())
	case "f4", "e":
		return m, m.openWith(editor())
	case "o":
		return m, m.openWith("xdg-open")
	case "f5", "c":
		return m, m.copyMarked()
	case "f6", "m":
		return m, m.moveMarked()
	case "f2", "r", "shift+f6":
		return m, m.rename()
	case "f7", "n":
		m.startPrompt(modeInput, "new folder: ", "", func(name string) tea.Cmd { return m.mkdir(name) })
	case "f8", "delete":
		return m, m.deleteMarked()
	case "f9", "s":
		return m, m.toggleSync()
	case "f10", "q":
		return m, tea.Quit
	}
	return m, nil
}

func (m *model) startPrompt(md mode, prompt, value string, then func(string) tea.Cmd) {
	m.mode = md
	m.input.Prompt = prompt
	m.input.SetValue(value)
	m.input.CursorEnd()
	m.input.Focus()
	m.onInput = then
}

func (m model) promptKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.pane()
	switch k.String() {
	case "esc":
		if m.mode == modeFilter {
			p.filter = ""
			p.applyFilter()
		}
		m.mode = modeNormal
		m.input.Blur()
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		md := m.mode
		m.mode = modeNormal
		m.input.Blur()
		switch md {
		case modeCommand:
			return m, m.command(text)
		case modeInput:
			if text != "" && m.onInput != nil {
				return m, m.onInput(text)
			}
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	if m.mode == modeFilter {
		p.filter = m.input.Value() // filter as you type
		p.applyFilter()
	}
	return m, cmd
}

// ---------- actions ----------

func (m *model) goUp(i int) tea.Cmd {
	p := m.panes[i]
	parent := p.loc.Parent()
	if parent == p.loc {
		return nil
	}
	from := p.loc.Base()
	p.loc, p.filter, p.marked = parent, "", map[string]bool{}
	cmd := m.load(i)
	return tea.Sequence(cmd, func() tea.Msg { return selectMsg{i, from} })
}

type selectMsg struct {
	pane int
	name string
}

func (m *model) enter() tea.Cmd {
	p := m.pane()
	e := p.current()
	if e.Name == "" {
		return nil
	}
	if !e.Dir {
		return m.openWith("xdg-open")
	}
	p.loc, p.filter, p.marked, p.cursor, p.top = p.loc.Join(e.Name), "", map[string]bool{}, 0, 0
	return m.load(m.active)
}

func (m *model) openDrive(name string) tea.Cmd {
	p := m.pane()
	if name == "local" {
		p.loc = Location{"", os.Getenv("HOME")}
	} else {
		p.loc = Location{name, ""}
	}
	p.filter, p.marked, p.cursor, p.top = "", map[string]bool{}, 0, 0
	return m.load(m.active)
}

func (m *model) startJob(desc string, id int64, err error) {
	if err != nil {
		m.say("error: " + err.Error())
		return
	}
	verb, _, _ := strings.Cut(desc, " ")
	m.jobs = append(m.jobs, &job{id: id, verb: verb, desc: desc})
	m.progress = true // like Norton Commander: show what is happening
}

func (m *model) copyMarked() tea.Cmd {
	p, o := m.pane(), m.other()
	ts := p.targets()
	if len(ts) == 0 {
		return nil
	}
	if p.loc == o.loc {
		m.say("both panes show the same folder")
		return nil
	}
	for _, e := range ts {
		id, err := Copy(m.rc, p.loc.Join(e.Name), e.Dir, o.loc)
		m.startJob("copy "+e.Name+" → "+o.loc.String(), id, err)
	}
	p.marked = map[string]bool{}
	return nil
}

func (m *model) moveMarked() tea.Cmd {
	p, o := m.pane(), m.other()
	ts := p.targets()
	if len(ts) == 0 || p.loc == o.loc {
		return nil
	}
	m.question = fmt.Sprintf("Move %s to %s?", describe(ts), o.loc)
	m.mode = modeConfirm
	m.onConfirm = func() tea.Cmd {
		for _, e := range ts {
			id, err := Move(m.rc, p.loc.Join(e.Name), e.Dir, o.loc, false)
			m.startJob("move "+e.Name+" → "+o.loc.String(), id, err)
		}
		p.marked = map[string]bool{}
		return nil
	}
	return nil
}

func (m *model) deleteMarked() tea.Cmd {
	p := m.pane()
	ts := p.targets()
	if len(ts) == 0 {
		return nil
	}
	where := "from this computer"
	if !p.loc.Local() {
		where = "from " + p.loc.Remote
	}
	m.question = fmt.Sprintf("Delete %s %s? This cannot be undone.", describe(ts), where)
	m.mode = modeConfirm
	m.onConfirm = func() tea.Cmd {
		for _, e := range ts {
			id, err := Delete(m.rc, p.loc.Join(e.Name), e.Dir)
			m.startJob("delete "+e.Name, id, err)
		}
		p.marked = map[string]bool{}
		return nil
	}
	return nil
}

func (m *model) rename() tea.Cmd {
	p := m.pane()
	e := p.current()
	if e.Name == "" {
		return nil
	}
	m.startPrompt(modeInput, "rename to: ", e.Name, func(name string) tea.Cmd {
		if name == e.Name || strings.Contains(name, "/") {
			return nil
		}
		id, err := Move(m.rc, p.loc.Join(e.Name), e.Dir, p.loc.Join(name), true)
		m.startJob("rename "+e.Name+" → "+name, id, err)
		return nil
	})
	return nil
}

func (m *model) mkdir(name string) tea.Cmd {
	l := m.pane().loc.Join(name)
	rc := m.rc
	return func() tea.Msg { return doneMsg{Mkdir(rc, l)} }
}

// toggleSync keeps the folders of the two panes the same, both ways:
// any two places (this computer, iCloud, another iCloud, S3, Google ...).
func (m *model) toggleSync() tea.Cmd {
	a, b := m.panes[0].loc, m.panes[1].loc
	if a == b {
		m.say("both panes show the same folder")
		return nil
	}
	if FindPair(LoadPairs(), a, b) < 0 {
		m.question = fmt.Sprintf("Keep %s and %s the same, both ways, every 5 minutes?", a, b)
	} else {
		m.question = fmt.Sprintf("Stop keeping %s and %s the same? Files stay where they are.", a, b)
	}
	m.mode = modeConfirm
	m.onConfirm = func() tea.Cmd {
		on, err := ToggleSync(a, b)
		if err != nil {
			m.say("error: " + err.Error())
			return nil
		}
		if !on {
			m.say("stopped syncing " + a.String() + " ⇄ " + b.String())
			return m.reloadAll()
		}
		m.syncNow(LoadPairs()[FindPair(LoadPairs(), a, b)])
		return m.reloadAll()
	}
	return nil
}

// syncNow runs a pair in the daemon, with the progress window.
func (m *model) syncNow(p SyncPair) {
	id, err := StartSync(m.rc, p)
	m.startJob("sync "+short(p.Path1)+" ⇄ "+short(p.Path2), id, err)
	if err == nil {
		pc := p
		m.jobs[len(m.jobs)-1].pair = &pc
	}
}

func short(spec string) string {
	if home := os.Getenv("HOME"); home != "" && strings.HasPrefix(spec, home) {
		return "~" + strings.TrimPrefix(spec, home)
	}
	return spec
}

func runSyncCmd() tea.Cmd {
	return func() tea.Msg {
		err := RunSync(func(string) {})
		if err != nil {
			return flashMsg("sync finished with errors: see `cnc sync` or ~/.config/cnc/sync.json")
		}
		return flashMsg("sync done")
	}
}

// openWith opens the file under the cursor with a program. Cloud files
// are read through the mount (downloading on demand) or, without the
// mount, fetched to a temporary copy first.
func (m *model) openWith(prog string) tea.Cmd {
	p := m.pane()
	e := p.current()
	if e.Name == "" || e.Dir {
		return nil
	}
	loc := p.loc.Join(e.Name)
	rc := m.rc
	return func() tea.Msg {
		path, err := localCopy(rc, loc)
		if err != nil {
			return errMsg{err}
		}
		if prog == "xdg-open" {
			cmd := exec.Command("xdg-open", path)
			cmd.Start()
			go cmd.Wait()
			return flashMsg("opened " + e.Name)
		}
		return execMsg{prog, path}
	}
}

type execMsg struct{ prog, path string }

func localCopy(rc *RC, l Location) (string, error) {
	if l.Local() {
		return l.Path, nil
	}
	if mp := l.MountPath(); mounted(l.Remote) {
		return mp, nil
	}
	dir := filepath.Join(os.TempDir(), "cnc")
	os.MkdirAll(dir, 0o700)
	dst := filepath.Join(dir, l.Base())
	err := rc.Call("operations/copyfile", map[string]any{
		"srcFs": l.fs(), "srcRemote": l.remote(), "dstFs": "/", "dstRemote": strings.TrimPrefix(dst, "/"),
	}, nil)
	return dst, err
}

func mounted(remote string) bool {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return false
	}
	return strings.Contains(string(data), " "+mountDir(remote)+" fuse.rclone ")
}

func pager() string {
	if p := os.Getenv("PAGER"); p != "" {
		return p
	}
	return "less"
}

func editor() string {
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if e := os.Getenv(v); e != "" {
			return e
		}
	}
	return "nvim"
}

func describe(es []Entry) string {
	if len(es) == 1 {
		return "“" + es[0].Name + "”"
	}
	return fmt.Sprintf("%d items", len(es))
}

// ---------- the command line ----------

func (m *model) command(line string) tea.Cmd {
	f := strings.Fields(line)
	if len(f) == 0 {
		return nil
	}
	arg := strings.TrimSpace(strings.TrimPrefix(line, f[0]))
	switch f[0] {
	case "q", "q!", "qa", "quit", "wq", "x":
		return tea.Quit
	case "cd":
		p := m.pane()
		switch {
		case arg == "" || arg == "~":
			p.loc = Location{"", os.Getenv("HOME")}
		case strings.Contains(arg, ":") && !strings.HasPrefix(arg, "/"):
			parts := strings.SplitN(arg, ":", 2)
			p.loc = Location{parts[0], strings.Trim(parts[1], "/")}
		case strings.HasPrefix(arg, "~"):
			p.loc = Location{"", filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(arg, "~"))}
		case filepath.IsAbs(arg):
			p.loc = Location{"", arg}
		default:
			p.loc = p.loc.Join(arg)
		}
		p.filter, p.marked, p.cursor, p.top = "", map[string]bool{}, 0, 0
		return m.load(m.active)
	case "mkdir":
		if arg != "" {
			return m.mkdir(arg)
		}
	case "sync":
		ps := LoadPairs()
		if len(ps) == 0 {
			m.say("nothing to sync yet: open two folders and press F9")
		}
		for _, p := range ps {
			m.syncNow(p)
		}
	case "drive", "d":
		if arg != "" {
			return m.openDrive(arg)
		}
	case "h", "help":
		m.help = true
	case "login":
		return tea.ExecProcess(loginCommand(), func(error) tea.Msg { return flashMsg("press D to open the new cloud") })
	default:
		m.say("unknown command: " + f[0] + "  (? for help)")
	}
	return nil
}

// ---------- drawing ----------

func (m model) View() string {
	if m.w == 0 {
		return ""
	}
	if m.help {
		return m.helpView()
	}
	half := m.w / 2
	ph := m.h - 3
	left := m.panes[0].view(&m, half, ph, m.active == 0)
	right := m.panes[1].view(&m, m.w-half, ph, m.active == 1)
	body := lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	if m.mode == modeDrives {
		body = overlayCenter(body, m.drivesView(), m.w, ph)
	}
	if m.progress && m.running() > 0 {
		body = overlayCenter(body, m.progressView(), m.w, ph)
	}
	return lipgloss.JoinVertical(lipgloss.Left, body, m.infoLine(), m.statusLine(), m.keyBar())
}

// infoLine shows transfers in progress, or what the cursor is on.
func (m model) infoLine() string {
	s := m.s
	for _, j := range m.jobs {
		if j.err != "" {
			return padRight(s.red.Render(" ✗ "+j.desc+": "+j.err), m.w)
		}
	}
	for _, j := range m.jobs {
		if !j.done {
			pct := 0.0
			if j.stats.TotalBytes > 0 {
				pct = float64(j.stats.Bytes) / float64(j.stats.TotalBytes)
			}
			barW := 20
			n := int(pct * float64(barW))
			bar := s.accent.Render(strings.Repeat("━", n)) + s.muted.Render(strings.Repeat("─", barW-n))
			more := ""
			if k := m.running() - 1; k > 0 {
				more = fmt.Sprintf("  +%d more", k)
			}
			return padRight(fmt.Sprintf(" %s %s %s / %s  %s/s%s", s.fg.Render(ansi.Truncate(j.desc, m.w/2, "…")), bar,
				humanSize(j.stats.Bytes), humanSize(j.stats.TotalBytes), humanSize(int64(j.stats.Speed)), more), m.w)
		}
	}
	if len(m.jobs) > 0 {
		for _, j := range m.jobs {
			if j.cancelled {
				return padRight(s.yellow.Render(" ⨯ cancelled"), m.w)
			}
		}
		return padRight(s.green.Render(" ✓ done"), m.w)
	}
	e := m.pane().current()
	if e.Name == "" {
		return strings.Repeat(" ", m.w)
	}
	info := fmt.Sprintf(" %s  %s  %s", e.Name, humanSize(e.Size), e.ModTime.Format("2 Jan 2006 15:04"))
	if e.Dir {
		info = fmt.Sprintf(" %s/  folder  %s", e.Name, e.ModTime.Format("2 Jan 2006 15:04"))
	} else if !m.pane().loc.Local() {
		if e.Cached {
			info += "  ✓ on this computer"
		} else {
			info += "  ☁ in the cloud, downloads when opened"
		}
	}
	return padRight(s.dim.Render(ansi.Truncate(info, m.w, "…")), m.w)
}

func (m model) running() int {
	n := 0
	for _, j := range m.jobs {
		if !j.done {
			n++
		}
	}
	return n
}

func (m model) statusLine() string {
	s := m.s
	badge := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(m.th.Bg))
	var left string
	switch m.mode {
	case modeCommand, modeFilter, modeInput:
		left = badge.Background(lipgloss.Color(m.th.Yellow)).Render(map[mode]string{modeCommand: " COMMAND ", modeFilter: " FILTER ", modeInput: " INPUT "}[m.mode]) + " " + m.input.View()
	case modeConfirm:
		left = badge.Background(lipgloss.Color(m.th.Red)).Render(" CONFIRM ") + " " + s.fg.Render(m.question) + s.dim.Render("  y / n")
	default:
		left = badge.Background(lipgloss.Color(m.th.Green)).Render(" NORMAL ")
		if m.pending != "" {
			left += s.dim.Render(" " + m.pending + "…")
		}
		if m.flash != "" {
			left += " " + s.yellow.Render(m.flash)
		}
	}
	return padRight(left, m.w)
}

// keyBar is Norton Commander's function-key line, in the theme's colours.
func (m model) keyBar() string {
	s := m.s
	keys := [][2]string{{"1", "Help"}, {"2", "Rename"}, {"3", "View"}, {"4", "Edit"}, {"5", "Copy"},
		{"6", "Move"}, {"7", "Mkdir"}, {"8", "Delete"}, {"9", "Sync"}, {"10", "Quit"}}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(s.accent.Bold(true).Render(k[0]) + s.dim.Render(k[1]) + "  ")
	}
	b.WriteString(s.muted.Render("· hjkl  space mark  / filter  : cmd  D drive"))
	return padRight(ansi.Truncate(b.String(), m.w, ""), m.w)
}

func (m model) drivesView() string {
	s := m.s
	var lines []string
	for i, d := range m.drives {
		label := "\U000F02CA  " + d + ":"
		switch d {
		case "local":
			label = "\U000F02CA  this computer"
		case "+":
			label = "+  link a cloud…"
		default:
			label = serviceIcon(m.types[d]) + "  " + serviceName(m.types[d]) + s.dim.Render(" · "+d)
		}
		if i == m.driveSel {
			lines = append(lines, s.sel.Render(" "+padRight(ansi.Strip(label), 34)+" "))
		} else {
			lines = append(lines, " "+padRight(s.fg.Render(label), 34)+" ")
		}
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(m.th.Accent)).
		Render(strings.Join(lines, "\n"))
}

func (m model) helpView() string {
	s := m.s
	h := func(k, d string) string { return s.accent.Render(padRight(k, 15)) + s.fg.Render(d) }
	title := func(t string) string { return s.green.Bold(true).Render(t) }
	left := []string{
		title("Moving"),
		h("j k  ↓ ↑", "down / up"), h("h ← Backspace", "parent folder"), h("l → Enter", "open folder or file"),
		h("gg G", "first / last"), h("Ctrl+d / u", "half a page"), h("Tab", "other pane"),
		h("/", "filter as you type"), h("D Alt+1 Alt+2", "disk or cloud"), h("=", "same folder both sides"),
		h("Ctrl+r", "refresh"), h("P", "progress window"),
		"",
		title("Commands"),
		h(":cd path", "~/…, /…, icloud:Docs"), h(":mkdir name", "new folder"), h(":sync", "sync now"),
		h(":drive icloud", "pane to a cloud"), h(":q F10 q", "quit"),
	}
	right := []string{
		title("Files") + s.dim.Render("  marked, else the cursor"),
		h("Space Insert", "mark · * invert · Esc"), h("F5 c yy", "copy to other pane"), h("F6 m", "move to other pane"),
		h("F2 r", "rename"), h("F7 n", "new folder"), h("F8 dd Del", "delete (asks first)"),
		h("F3 v", "view ($PAGER)"), h("F4 e", "edit ($EDITOR)"), h("o", "open with its app"),
		h("F9 s", "two-way sync of the panes"),
		"",
		title("Marks"),
		s.dim.Render("☁ only in the cloud, downloads"), s.dim.Render("  when opened"),
		s.green.Render("✓") + s.dim.Render(" also on this computer"), s.dim.Render("⇅ synced folder (in the title)"),
	}
	body := lipgloss.JoinHorizontal(lipgloss.Top, strings.Join(left, "\n"), "    ", strings.Join(right, "\n"))
	head := s.bold.Render("cnc") + s.dim.Render("  Norton Commander panes, Vim keys · any key closes")
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(m.th.Accent)).
		Padding(0, 2).Render(head + "\n\n" + body)
	return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, box)
}

func overlayCenter(base, box string, w, h int) string {
	bl := strings.Split(base, "\n")
	ol := strings.Split(box, "\n")
	bw := ansi.StringWidth(ol[0])
	x, y := max(0, (w-bw)/2), max(0, (h-len(ol))/2)
	for i, l := range ol {
		if y+i >= len(bl) {
			break
		}
		line := bl[y+i]
		bl[y+i] = ansi.Truncate(line, x, "") + l + ansi.TruncateLeft(line, x+bw, "")
	}
	return strings.Join(bl, "\n")
}

// ---------- the progress window ----------

func (m model) progressTitle() string {
	verbs := map[string]bool{}
	n := 0
	for _, j := range m.jobs {
		if !j.done {
			verbs[j.verb] = true
			n++
		}
	}
	title := "the transfer"
	if len(verbs) == 1 {
		for v := range verbs {
			title = map[string]string{"copy": "copying", "move": "moving", "delete": "deleting", "rename": "renaming", "sync": "syncing"}[v]
		}
	}
	if n > 1 {
		title += fmt.Sprintf(" (%d jobs)", n)
	}
	return title
}

// totals adds up every running job.
func (m model) totals() (st Stats, items []Running, eta float64) {
	for _, j := range m.jobs {
		if j.done {
			continue
		}
		st.Bytes += j.stats.Bytes
		st.TotalBytes += j.stats.TotalBytes
		st.Speed += j.stats.Speed
		st.Transfers += j.stats.Transfers
		st.Total += j.stats.Total
		st.Deletes += j.stats.Deletes
		items = append(items, j.stats.Transferring...)
		if j.stats.ETA != nil && *j.stats.ETA > eta {
			eta = *j.stats.ETA
		}
	}
	return
}

func (m model) bar(frac float64, w int) string {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n := int(frac * float64(w))
	return m.s.accent.Render(strings.Repeat("█", n)) + m.s.muted.Render(strings.Repeat("░", w-n))
}

func (m model) progressView() string {
	s := m.s
	w := min(70, m.w-8)
	st, items, eta := m.totals()
	title := m.progressTitle()
	var lines []string
	lines = append(lines, s.bold.Render(strings.ToUpper(title[:1])+title[1:]))
	for _, j := range m.jobs {
		if !j.done {
			lines = append(lines, s.dim.Render(ansi.Truncate(j.desc, w, "…")))
			break
		}
	}
	lines = append(lines, "")
	for i, it := range items {
		if i == 3 {
			lines = append(lines, s.dim.Render(fmt.Sprintf("… and %d more files at once", len(items)-3)))
			break
		}
		lines = append(lines, s.fg.Render(ansi.Truncate(filepath.Base(it.Name), w, "…")))
		lines = append(lines, m.bar(float64(it.Percentage)/100, w-6)+s.dim.Render(fmt.Sprintf(" %3d%%", it.Percentage)))
	}
	if len(items) == 0 {
		lines = append(lines, s.dim.Render("preparing…"))
	}
	lines = append(lines, "")
	frac := 0.0
	if st.TotalBytes > 0 {
		frac = float64(st.Bytes) / float64(st.TotalBytes)
	}
	lines = append(lines, s.fg.Render("Total"), m.bar(frac, w-6)+s.dim.Render(fmt.Sprintf(" %3d%%", int(frac*100))))
	detail := fmt.Sprintf("%s of %s", humanSize(st.Bytes), humanSize(st.TotalBytes))
	if st.Total > 0 {
		detail = fmt.Sprintf("%d of %d files · ", st.Transfers, st.Total) + detail
	}
	if st.Speed > 0 {
		detail += " · " + humanSize(int64(st.Speed)) + "/s"
	}
	if eta > 0 {
		detail += " · " + leftTime(eta)
	}
	if st.Deletes > 0 {
		detail += fmt.Sprintf(" · %d deleted", st.Deletes)
	}
	lines = append(lines, s.dim.Render(detail), "")
	btn := func(label string, on bool) string {
		st := lipgloss.NewStyle().Padding(0, 1).Foreground(lipgloss.Color(m.th.Fg)).Background(lipgloss.Color(m.th.Sel))
		if on {
			st = st.Foreground(lipgloss.Color(m.th.Bg)).Background(lipgloss.Color(m.th.Red))
		}
		return st.Render(label)
	}
	lines = append(lines, lipgloss.PlaceHorizontal(w, lipgloss.Center,
		btn("b  Background", false)+"   "+btn("Esc  Cancel", true)))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(m.th.Accent)).
		Padding(1, 2).Width(w + 4).Render(strings.Join(lines, "\n"))
}

func leftTime(sec float64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds left", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min left", int(d.Minutes()+0.5))
	default:
		return fmt.Sprintf("%dh %02dm left", int(d.Hours()), int(d.Minutes())%60)
	}
}

func serviceName(typ string) string {
	switch typ {
	case "iclouddrive":
		return "iCloud Drive"
	case "s3":
		return "S3"
	case "drive":
		return "Google Drive"
	case "dropbox":
		return "Dropbox"
	case "onedrive":
		return "OneDrive"
	case "sftp":
		return "SFTP"
	case "":
		return "cloud"
	}
	return typ
}

func serviceIcon(typ string) string {
	switch typ {
	case "iclouddrive":
		return "\U000F015F" // cloud
	case "s3":
		return "\U000F01BC" // database
	case "drive":
		return "\U000F02B6" // google drive
	case "dropbox":
		return "\U000F01E5"
	case "onedrive":
		return "\U000F03CA"
	case "sftp":
		return "\U000F048B" // server
	}
	return "\U000F02CA"
}
