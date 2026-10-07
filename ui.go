package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	modeChoice  // F9: which kind of sync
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
	lj        *localJob // a job cnc runs itself (pinning)
	then      func(m *model, ok bool, st JobStatus) tea.Cmd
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
	onInput   func(*model, string) tea.Cmd
	question  string
	onConfirm func(*model) tea.Cmd
	pending   string // first key of gg, yy, dd
	jobs      []*job
	flash     string
	flashAt   time.Time
	drives    []string
	driveSel  int
	help      bool
	player    *exec.Cmd // the app opened last for a file (X closes it)
	playing   string
	progress  bool // the progress window is open (Esc cancels, b or F11 hides it)
	types     map[string]string
	remotes   []string // linked clouds, refreshed with every listing
	polling   bool     // a job status poll is under way
}

type (
	listedMsg struct {
		pane    int
		loc     Location
		entries []Entry
		err     error
		synced  bool
		linkTo  string
		remotes []string
	}
	polledMsg []polled
	tickMsg   time.Time
	doneMsg   struct {
		err  error
		text string // said when it worked
	}
	errMsg   struct{ err error }
	flashMsg string
)

// polled is one job's state, fetched off the UI thread.
type polled struct {
	id    int64
	st    JobStatus
	stats Stats
	err   error
}

func newModel(rc *RC, left, right Location) model {
	th := loadTheme()
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 4096
	m := model{rc: rc, th: th, s: newStyles(th), input: in, remotes: rc.Remotes()}
	m.panes[0], m.panes[1] = newPanel(left), newPanel(right)
	return m
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.load(0), m.load(1), tick(), func() tea.Msg { cleanOpenCache(); return nil }}
	for _, r := range m.remotes {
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

// load lists a pane's directory in the background, with what the title
// shows (synced, kept in the cloud).
func (m *model) load(i int) tea.Cmd {
	p := m.panes[i]
	p.loading, p.err = true, ""
	loc, rc := p.loc, m.rc
	return func() tea.Msg {
		msg := listedMsg{pane: i, loc: loc, remotes: rc.Remotes()}
		msg.synced = FindPair(LoadPairs(), loc, Location{}) >= 0
		if loc.Local() {
			if c, ok := cloudOf(loc.Path, msg.remotes); ok {
				msg.linkTo = c.String()
			}
		}
		msg.entries, msg.err = List(rc, loc)
		return msg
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
		p.synced, p.linkTo = msg.synced, msg.linkTo
		if msg.remotes != nil {
			m.remotes = msg.remotes
		}
		if msg.err != nil {
			p.err = msg.err.Error()
			p.setEntries(nil)
			return m, nil
		}
		p.setEntries(msg.entries)
		return m, nil
	case tickMsg:
		changed := false
		var next []tea.Cmd
		var ids []int64
		for _, j := range m.jobs {
			if j.done {
				continue
			}
			if j.lj == nil {
				ids = append(ids, j.id)
				continue
			}
			stats, done, err := j.lj.snapshot()
			j.stats = stats
			if done {
				j.done, j.at, changed = true, time.Now(), true
				if err != nil && !j.cancelled {
					j.err = err.Error()
				}
				if j.then != nil && !j.cancelled {
					next = append(next, j.then(&m, err == nil, JobStatus{}))
				}
			}
		}
		if len(ids) > 0 && !m.polling {
			// rclone is asked off the UI thread, so a busy daemon never
			// freezes the screen.
			m.polling = true
			rc := m.rc
			next = append(next, func() tea.Msg {
				out := make(polledMsg, 0, len(ids))
				for _, id := range ids {
					st, stats, err := rc.Job(id)
					out = append(out, polled{id, st, stats, err})
				}
				return out
			})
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
		next = append(next, tick())
		if changed {
			next = append(next, m.reloadAll())
		}
		return m, tea.Batch(next...)
	case polledMsg:
		m.polling = false
		var next []tea.Cmd
		for _, r := range msg {
			for _, j := range m.jobs {
				if j.lj != nil || j.id != r.id || j.done {
					continue
				}
				j.stats = r.stats
				st, err := r.st, r.err
				if err == nil && !st.Finished {
					continue
				}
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
				if j.then != nil && !j.cancelled {
					next = append(next, j.then(&m, err == nil && st.Success, st))
				}
				next = append(next, m.reloadAll())
			}
		}
		if m.running() == 0 {
			m.progress = false
		}
		return m, tea.Batch(next...)
	case doneMsg:
		if msg.err != nil {
			m.say("error: " + msg.err.Error())
		} else if msg.text != "" {
			m.say(msg.text)
		}
		cmd := m.reloadAll()
		return m, cmd
	case errMsg:
		m.say("error: " + msg.err.Error())
		return m, nil
	case flashMsg:
		m.say(string(msg))
		return m, nil
	case playerMsg:
		if m.player != nil && m.player.Process != nil {
			syscall.Kill(-m.player.Process.Pid, syscall.SIGTERM) // one player at a time
		}
		m.player, m.playing = msg.cmd, msg.name
		m.say("opened " + msg.name + " in its own window · X closes it")
		return m, nil
	case keepMsg:
		cmd := m.startKeep(msg.src, msg.dst)
		return m, cmd
	case selectMsg:
		m.panes[msg.pane].selectName(msg.name)
		return m, nil
	case execMsg:
		parts := strings.Fields(msg.prog)
		cmd := exec.Command(parts[0], append(parts[1:], msg.path)...)
		if msg.upload == nil {
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return doneMsg{err: err} })
		}
		// Editing a downloaded copy of a cloud file: send it back if it
		// changed, or the edit would be lost.
		before, _ := os.Stat(msg.path)
		path, dst := msg.path, *msg.upload
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
			after, serr := os.Stat(path)
			if err != nil || serr != nil || before == nil ||
				(after.ModTime().Equal(before.ModTime()) && after.Size() == before.Size()) {
				return doneMsg{err: err}
			}
			return editedMsg{path, dst}
		})
	case editedMsg:
		id, err := m.rc.Async("operations/copyfile", map[string]any{
			"srcFs": "/", "srcRemote": strings.TrimPrefix(msg.path, "/"), "dstFs": msg.dst.fs(), "dstRemote": msg.dst.remote(),
		})
		m.startJob("upload "+msg.dst.Base()+" (your edit) → "+msg.dst.Parent().String(), id, err)
		kept := "your edit is kept in " + msg.path + " for a day: copy it to the cloud with F5"
		if err != nil {
			m.say("error: upload failed, " + kept)
			return m, nil
		}
		m.jobs[len(m.jobs)-1].then = func(m *model, ok bool, _ JobStatus) tea.Cmd {
			if !ok {
				return func() tea.Msg { return flashMsg("upload failed, " + kept) }
			}
			return nil
		}
		return m, nil
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

// ---------- keys ----------

func (m model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		// Asks while jobs run, like q; a second Ctrl+C quits anyway.
		if m.running() == 0 || m.mode == modeConfirm {
			return m, tea.Quit
		}
		m.help = false
		return m, m.quit()
	}
	if m.help {
		m.help = false
		return m, nil
	}
	if m.progress && m.mode == modeNormal {
		switch key {
		case "esc":
			m.question = "Cancel " + m.progressTitle() + "? Files already done stay done."
			m.mode = modeConfirm
			m.onConfirm = func(m *model) tea.Cmd {
				for _, j := range m.jobs {
					if !j.done {
						j.cancelled = true
						if j.lj != nil {
							j.lj.cancel()
						} else {
							m.rc.Stop(j.id)
						}
					}
				}
				m.progress = false
				m.say("cancelled")
				return nil
			}
		case "b", "enter", " ", "f11", "w":
			m.progress = false
			m.say("still working in the background · F11 shows the progress again")
		}
		return m, nil
	}
	switch m.mode {
	case modeConfirm:
		m.mode = modeNormal
		if key == "y" || key == "Y" || key == "enter" {
			cmd := m.onConfirm(&m) // it changes m: run it before m is returned
			return m, cmd
		}
		m.say("cancelled")
		return m, nil
	case modeCommand, modeFilter, modeInput:
		return m.promptKey(k)
	case modeChoice:
		m.mode = modeNormal
		switch key {
		case "1":
			cmd := m.toggleSync()
			return m, cmd
		case "2":
			cmd := m.keepInCloud()
			return m, cmd
		}
		m.say("cancelled")
		return m, nil
	case modeDrives:
		switch key {
		case "j", "down":
			m.driveSel = min(len(m.drives)-1, m.driveSel+1)
		case "k", "up":
			m.driveSel = max(0, m.driveSel-1)
		case "enter", "l":
			m.mode = modeNormal
			if m.drives[m.driveSel] == "+" {
				return m, tea.ExecProcess(loginCommand(), func(error) tea.Msg { return flashMsg("press F10 to open the new cloud") })
			}
			cmd := m.openDrive(m.drives[m.driveSel])
			return m, cmd
		case "esc", "q", "h", "f10":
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
			cmd := m.copyMarked()
			return m, cmd
		case "dd":
			cmd := m.deleteMarked()
			return m, cmd
		}
	}
	rows := max(1, m.h-6)
	switch key {
	case "j", "down":
		p.move(1)
	case "k", "up":
		p.move(-1)
	case "G", "end":
		p.cursor = max(0, len(p.shown)-1)
	case "home":
		p.cursor = 0
	case "ctrl+d", "pgdown":
		p.move(rows / 2)
	case "ctrl+u", "pgup":
		p.move(-rows / 2)
	case "g", "y", "d":
		m.pending = key
	case "h", "left", "backspace":
		cmd := m.goUp(m.active)
		return m, cmd
	case "l", "right", "enter":
		cmd := m.enter()
		return m, cmd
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
		o := m.other()
		o.loc, o.filter, o.marked, o.cursor, o.top = p.loc, "", map[string]bool{}, 0, 0
		cmd := m.load(1 - m.active)
		return m, cmd
	case "ctrl+r":
		cmd := m.reloadAll()
		return m, cmd
	case "X":
		if m.player != nil && m.player.Process != nil {
			syscall.Kill(-m.player.Process.Pid, syscall.SIGTERM) // the whole app, not just its launcher
			m.say("closed " + m.playing)
			m.player, m.playing = nil, ""
		}
	case "T":
		loc, rc := m.pane().loc, m.rc
		return m, func() tea.Msg {
			argv, err := terminalCommand(rc, loc)
			if err == nil {
				err = openTerminal(argv)
			}
			if err != nil {
				return errMsg{err}
			}
			return flashMsg("terminal opened in " + loc.String())
		}
	case "f11", "w":
		if m.running() > 0 {
			m.progress = true
		} else {
			m.say("no background jobs")
		}
	case "p":
		cmd := m.pin()
		return m, cmd
	case "u":
		cmd := m.unpin()
		return m, cmd
	case "f10", "D", "alt+1", "alt+2":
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
		cmd := m.openWith(pager())
		return m, cmd
	case "f4", "e":
		cmd := m.openWith(editor())
		return m, cmd
	case "o":
		cmd := m.openWith("")
		return m, cmd
	case "f5", "c":
		cmd := m.copyMarked()
		return m, cmd
	case "f6", "m":
		cmd := m.moveMarked()
		return m, cmd
	case "f2", "r", "shift+f6":
		cmd := m.rename()
		return m, cmd
	case "f7", "n":
		m.startPrompt(modeInput, "new folder: ", "", func(m *model, name string) tea.Cmd { return m.mkdir(name) })
	case "f8", "delete":
		cmd := m.deleteMarked()
		return m, cmd
	case "f9", "s":
		a, b := m.panes[0].loc, m.panes[1].loc
		if FindPair(LoadPairs(), a, b) >= 0 {
			cmd := m.toggleSync() // already paired: offer to stop
			return m, cmd
		}
		m.mode = modeChoice
	case "f12", "q":
		return m, m.quit()
	}
	return m, nil
}

// quit leaves cnc, asking first while something is still running: quitting
// stops rclone, which cuts a copy, move or sync off half way.
func (m *model) quit() tea.Cmd {
	n := m.running()
	if n == 0 {
		return tea.Quit
	}
	m.question = fmt.Sprintf("%s still running. Quit and stop %s?", plural(n, "job is", "jobs are"), map[bool]string{true: "it", false: "them"}[n == 1])
	m.mode = modeConfirm
	m.onConfirm = func(m *model) tea.Cmd { return tea.Quit }
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (m *model) startPrompt(md mode, prompt, value string, then func(*model, string) tea.Cmd) {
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
			cmd := m.command(text)
			return m, cmd
		case modeInput:
			if text != "" && m.onInput != nil {
				cmd := m.onInput(&m, text)
				return m, cmd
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
	p.loc, p.filter, p.marked, p.cursor, p.top = parent, "", map[string]bool{}, 0, 0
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
		return m.openWith("")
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

// clashes lists the entries whose name is already taken in names.
func clashes(ts []Entry, existing []Entry) []Entry {
	have := map[string]bool{}
	for _, e := range existing {
		have[e.Name] = true
	}
	var out []Entry
	for _, e := range ts {
		if have[e.Name] {
			out = append(out, e)
		}
	}
	return out
}

// replaceNote is how the question warns about names already taken.
func replaceNote(cl []Entry, where string) string {
	if len(cl) == 0 {
		return ""
	}
	return fmt.Sprintf(" %s already in %s and will be replaced (folders are merged).", describeTaken(cl), where)
}

func describeTaken(es []Entry) string {
	if len(es) == 1 {
		return describe(es) + " is"
	}
	return describe(es) + " are"
}

// intoItself says why a folder cannot go into the other pane's folder.
// Both panes may show the same files by different ways (a link, the mount
// folder, the cloud itself), so this compares where they really are.
func (m *model) intoItself(p *panel, ts []Entry, dst Location) string {
	if m.canon(p.loc) == m.canon(dst) {
		return "both panes show the same folder"
	}
	real := m.canon(dst)
	for _, e := range ts {
		if e.Dir && real.Inside(m.canon(p.loc.Join(e.Name))) {
			return "cannot put “" + e.Name + "” inside itself"
		}
	}
	return ""
}

// canon is where a location really is: links followed, and a path in a
// cloud's mount named as that cloud.
func (m *model) canon(l Location) Location {
	if !l.Local() {
		return Location{l.Remote, trimSlashes(l.Path)}
	}
	if c, ok := cloudOf(l.Path, m.remotes); ok {
		return Location{c.Remote, trimSlashes(c.Path)}
	}
	if real, err := filepath.EvalSymlinks(l.Path); err == nil {
		return Location{"", real}
	}
	return l
}

// holdsMount names a disk or cloud mounted at a local path or inside it:
// deleting or moving that folder would go into the mount and empty it.
func holdsMount(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return ""
	}
	unesc := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		mp := unesc.Replace(f[1])
		if mp == real || strings.HasPrefix(mp, strings.TrimSuffix(real, "/")+"/") {
			return mp
		}
	}
	return ""
}

// source is where a copy reads an entry from. A link is followed: a
// folder kept in the cloud is read straight from the cloud, any other
// link from what it points to.
func (m *model) source(p *panel, e Entry) Location {
	l := p.loc.Join(e.Name)
	if !l.Local() || !e.Link {
		return l
	}
	if c, ok := cloudOf(l.Path, m.remotes); ok {
		return c
	}
	if real, err := filepath.EvalSymlinks(l.Path); err == nil {
		return Location{"", real}
	}
	return l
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
	if why := m.intoItself(p, ts, o.loc); why != "" {
		m.say(why)
		return nil
	}
	replace := map[string]bool{}
	for _, e := range clashes(ts, o.all) {
		replace[e.Name] = true
	}
	start := func(m *model) tea.Cmd {
		for _, e := range ts {
			src := m.source(p, e)
			id, err := copyAs(m.rc, src, e.Dir, o.loc.Join(e.Name), replace[e.Name])
			m.startJob("copy "+e.Name+" → "+o.loc.String(), id, err)
		}
		p.marked = map[string]bool{}
		return nil
	}
	if cl := clashes(ts, o.all); len(cl) > 0 {
		m.question = "Copy " + describe(ts) + " to " + o.loc.String() + "?" + replaceNote(cl, o.loc.String())
		m.mode = modeConfirm
		m.onConfirm = start
		return nil
	}
	return start(m)
}

// copyAs copies a file or folder to the full new location target.
// replace: the file there was confirmed to be replaced, so it is copied
// even when rclone would call it unchanged (same size and time).
func copyAs(rc *RC, src Location, isDir bool, target Location, replace bool) (int64, error) {
	if isDir {
		return rc.Async("sync/copy", map[string]any{
			"srcFs": src.fs() + src.remote(), "dstFs": target.fs() + target.remote(), "createEmptySrcDirs": true,
		})
	}
	in := map[string]any{
		"srcFs": src.fs(), "srcRemote": src.remote(), "dstFs": target.fs(), "dstRemote": target.remote(),
	}
	if replace {
		in["_config"] = map[string]any{"IgnoreTimes": true}
	}
	return rc.Async("operations/copyfile", in)
}

// moveLink moves a link itself (not what it points to) and keeps the
// record of a folder kept in the cloud pointing at it.
func moveLink(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", filepath.Base(to))
	}
	if err := os.Rename(from, to); err != nil {
		target, rerr := os.Readlink(from)
		if rerr != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil { // another disk: make it again there
			return err
		}
		if err := os.Remove(from); err != nil {
			return err
		}
	}
	return UpdatePairs(func(ps []SyncPair) []SyncPair {
		if i := FindLink(ps, from); i >= 0 {
			ps[i].Path1 = to
		}
		return ps
	})
}

func (m *model) moveMarked() tea.Cmd {
	p, o := m.pane(), m.other()
	ts := p.targets()
	if len(ts) == 0 || p.loc == o.loc {
		return nil
	}
	if why := m.intoItself(p, ts, o.loc); why != "" {
		m.say(why)
		return nil
	}
	if why := m.mountInside(p, ts); why != "" {
		m.say(why)
		return nil
	}
	for _, e := range ts {
		if e.Link && !o.loc.Local() {
			m.say("“" + e.Name + "” is a link: move it on this computer, or copy what it holds with F5")
			return nil
		}
	}
	cl := clashes(ts, o.all)
	replace := map[string]bool{}
	for _, e := range cl {
		replace[e.Name] = true
	}
	m.question = fmt.Sprintf("Move %s to %s?", describe(ts), o.loc) + replaceNote(cl, o.loc.String())
	m.mode = modeConfirm
	m.onConfirm = func(m *model) tea.Cmd {
		var errs []string
		for _, e := range ts {
			if e.Link {
				if err := moveLink(p.loc.Join(e.Name).Path, o.loc.Join(e.Name).Path); err != nil {
					errs = append(errs, e.Name+": "+err.Error())
				}
				continue
			}
			id, err := Move(m.rc, p.loc.Join(e.Name), e.Dir, o.loc, false, replace[e.Name])
			m.startJob("move "+e.Name+" → "+o.loc.String(), id, err)
		}
		p.marked = map[string]bool{}
		if len(errs) > 0 {
			m.say("error: " + strings.Join(errs, "; "))
		}
		return m.reloadAll()
	}
	return nil
}

// mountInside says why local folders cannot be deleted or moved as a
// whole: a disk or cloud is mounted there, and its files would go too.
func (m *model) mountInside(p *panel, ts []Entry) string {
	if !p.loc.Local() {
		return ""
	}
	for _, e := range ts {
		if e.Dir && !e.Link {
			if mp := holdsMount(p.loc.Join(e.Name).Path); mp != "" {
				return "“" + e.Name + "” holds " + mp + ", a mounted disk or cloud: its files would go too. Work inside it instead"
			}
		}
	}
	return ""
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
	} else if c, ok := cloudOf(p.loc.Path, m.remotes); ok {
		// A folder kept in the cloud, or the mount itself: deleting here
		// deletes in the cloud.
		where = "from " + c.Remote + " (this folder is in the cloud)"
	}
	if why := m.mountInside(p, ts); why != "" {
		m.say(why)
		return nil
	}
	var links, rest []Entry
	for _, e := range ts {
		if p.loc.Local() && e.Link {
			links = append(links, e)
		} else {
			rest = append(rest, e)
		}
	}
	switch {
	case len(rest) == 0:
		m.question = fmt.Sprintf("Remove the link %s? What it points to is not touched.", describe(links))
	case len(links) == 0:
		m.question = fmt.Sprintf("Delete %s %s? This cannot be undone.", describe(rest), where)
	default:
		m.question = fmt.Sprintf("Delete %s %s and remove %s (links only)? This cannot be undone.", describe(rest), where, plural(len(links), "link", "links"))
	}
	m.mode = modeConfirm
	m.onConfirm = func(m *model) tea.Cmd {
		var errs []string
		for _, e := range links {
			// Only the link: following it would delete the folder it
			// points to, in the cloud for a folder kept there.
			path := p.loc.Join(e.Name).Path
			if err := os.Remove(path); err != nil {
				errs = append(errs, e.Name+": "+err.Error())
				continue
			}
			UpdatePairs(func(ps []SyncPair) []SyncPair {
				if i := FindLink(ps, path); i >= 0 {
					ps = append(ps[:i], ps[i+1:]...)
				}
				return ps
			})
		}
		for _, e := range rest {
			id, err := Delete(m.rc, p.loc.Join(e.Name), e.Dir)
			m.startJob("delete "+e.Name, id, err)
		}
		p.marked = map[string]bool{}
		if len(errs) > 0 {
			m.say("error: " + strings.Join(errs, "; "))
		}
		return m.reloadAll()
	}
	return nil
}

func (m *model) rename() tea.Cmd {
	p := m.pane()
	e := p.current()
	if e.Name == "" {
		return nil
	}
	m.startPrompt(modeInput, "rename to: ", e.Name, func(m *model, name string) tea.Cmd {
		if name == e.Name || strings.Contains(name, "/") || name == "." || name == ".." {
			return nil
		}
		taken := false
		for _, x := range p.all {
			taken = taken || x.Name == name
		}
		do := func(m *model) tea.Cmd {
			if p.loc.Local() && e.Link {
				if err := moveLink(p.loc.Join(e.Name).Path, p.loc.Join(name).Path); err != nil {
					m.say("error: " + err.Error())
				}
				return m.reloadAll()
			}
			id, err := Move(m.rc, p.loc.Join(e.Name), e.Dir, p.loc.Join(name), true, taken)
			m.startJob("rename "+e.Name+" → "+name, id, err)
			return nil
		}
		for _, x := range p.all {
			if x.Name == name {
				if p.loc.Local() && e.Link {
					m.say("“" + name + "” already exists")
					return nil
				}
				m.question = fmt.Sprintf("“%s” already exists. Replace it with “%s”?", name, e.Name)
				if x.Dir || e.Dir {
					m.question = fmt.Sprintf("“%s” already exists. Merge “%s” into it, replacing files with the same name?", name, e.Name)
				}
				m.mode = modeConfirm
				m.onConfirm = do
				return nil
			}
		}
		return do(m)
	})
	return nil
}

func (m *model) mkdir(name string) tea.Cmd {
	l := m.pane().loc.Join(name)
	rc := m.rc
	return func() tea.Msg { return doneMsg{err: Mkdir(rc, l)} }
}

// toggleSync keeps the folders of the two panes the same, both ways:
// any two places (this computer, iCloud, another iCloud, S3, Google ...).
func (m *model) toggleSync() tea.Cmd {
	a, b := m.panes[0].loc, m.panes[1].loc
	if a == b || m.canon(a) == m.canon(b) || m.canon(a).Inside(m.canon(b)) || m.canon(b).Inside(m.canon(a)) {
		m.say("the two panes show the same files: nothing to sync")
		return nil
	}
	if FindPair(LoadPairs(), a, b) < 0 {
		m.question = fmt.Sprintf("Keep %s and %s the same, both ways, every 5 minutes?", a, b)
	} else {
		m.question = fmt.Sprintf("Stop keeping %s and %s the same? Files stay where they are.", a, b)
	}
	m.mode = modeConfirm
	m.onConfirm = func(m *model) tea.Cmd {
		on, pair, err := ToggleSync(a, b)
		if err != nil {
			m.say("error: " + err.Error())
			return nil
		}
		if !on {
			m.say("stopped syncing " + a.String() + " ⇄ " + b.String())
			return m.reloadAll()
		}
		m.syncNow(pair)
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

// openWith opens the file under the cursor: prog "" picks an app by the
// kind of file (in its own window), otherwise prog runs inside cnc's
// terminal (pager, editor). Cloud files are downloaded first. An edit
// always reaches the cloud: through the mount when there is one, or by
// uploading the changed copy when the editor closes.
func (m *model) openWith(prog string) tea.Cmd {
	p := m.pane()
	e := p.current()
	if e.Name == "" || e.Dir {
		return nil
	}
	loc := p.loc.Join(e.Name)
	k := kindOf(e.Name)
	editing := prog != "" && prog == editor()
	switch {
	case prog == "" && k == kindText:
		prog = pager()
	case prog == pager() && k != kindText && k != kindOther:
		prog = "" // F3 on a photo, a video or a PDF: show it in its app
	}
	open := func(path string, upload *Location) tea.Msg {
		if prog != "" {
			return execMsg{prog, path, upload}
		}
		cmd, err := launch(appCommand(path, k))
		if err != nil {
			return errMsg{err}
		}
		if k == kindVideo || k == kindAudio || k == kindImage {
			return playerMsg{cmd, e.Name}
		}
		return flashMsg("opened " + e.Name)
	}
	if editing {
		// Through the mount, saving writes to the cloud.
		if loc.Local() {
			return func() tea.Msg { return open(loc.Path, nil) }
		}
		if mounted(loc.Remote) {
			path := loc.MountPath()
			return func() tea.Msg { return open(path, nil) }
		}
	}
	// A folder kept in the cloud is read through the mount; playing from
	// there stutters, so fetch the file whole first, like any cloud file.
	if loc.Local() && e.InCloud && !e.Cached {
		if c, ok := cloudOf(p.loc.Path, m.remotes); ok {
			loc = c.Join(e.Name)
		}
	}
	if loc.Local() {
		return func() tea.Msg { return open(loc.Path, nil) }
	}
	var upload *Location
	if editing {
		up := loc
		upload = &up
	}
	dst := tempCopyPath(loc)
	ready := func(path string) tea.Msg {
		// A copy opened in an app is read-only, so the app says it cannot
		// save there instead of an edit quietly staying in the copy. The
		// editor gets a writable copy: it is uploaded when it closes.
		mode := os.FileMode(0o400)
		if editing {
			mode = 0o600
		}
		os.Chmod(path, mode)
		return open(path, upload)
	}
	if haveTempCopy(loc, e.Size, e.ModTime) {
		return func() tea.Msg { return ready(dst) }
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		m.say("error: " + err.Error())
		return nil
	}
	if err := roomFor(filepath.Dir(dst), e.Size); err != nil {
		m.say(err.Error())
		return nil
	}
	if st, err := os.Stat(dst); err == nil && st.Mode().Perm()&0o200 != 0 && st.ModTime().After(e.ModTime.Add(2*time.Second)) {
		// An edit whose upload failed: keep it aside, never overwrite it.
		kept := fmt.Sprintf("%s.unsent-edit-%d", dst, time.Now().Unix())
		os.Rename(dst, kept)
		m.say("an earlier edit that did not reach the cloud is kept as " + kept)
	}
	os.Remove(dst) // an older read-only copy would block the download
	id, err := m.rc.Async("operations/copyfile", map[string]any{
		"srcFs": loc.fs(), "srcRemote": loc.remote(), "dstFs": "/", "dstRemote": strings.TrimPrefix(dst, "/"),
	})
	m.startJob("download "+e.Name+" to open it", id, err)
	if err == nil {
		m.jobs[len(m.jobs)-1].then = func(m *model, ok bool, _ JobStatus) tea.Cmd {
			if !ok {
				return nil
			}
			return func() tea.Msg { return ready(dst) }
		}
	}
	return nil
}

// playerMsg: an app was opened for a file; X closes it.
type playerMsg struct {
	cmd  *exec.Cmd
	name string
}

// execMsg runs prog on path inside cnc's terminal; upload is where the
// file goes back to when it is a downloaded copy that may be edited.
type execMsg struct {
	prog, path string
	upload     *Location
}

// editedMsg: a downloaded copy was changed in the editor.
type editedMsg struct {
	path string
	dst  Location
}

func mounted(remote string) bool {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return false
	}
	// /proc/self/mounts writes spaces, tabs and backslashes as octal escapes.
	dir := strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`).Replace(mountDir(remote))
	return strings.Contains(string(data), " "+dir+" fuse.rclone ")
}

func pager() string {
	if p := strings.TrimSpace(os.Getenv("PAGER")); p != "" {
		return p
	}
	return "less"
}

func editor() string {
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if e := strings.TrimSpace(os.Getenv(v)); e != "" {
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
	case "q!", "qa!":
		return tea.Quit
	case "q", "qa", "quit", "wq", "x":
		return m.quit()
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
		n := 0
		for _, p := range LoadPairs() {
			if p.Mode != "" {
				continue // a folder kept in the cloud is the cloud folder
			}
			m.syncNow(p)
			n++
		}
		if n == 0 {
			m.say("nothing to sync yet: open two folders and press F9")
		}
	case "drive", "d":
		if arg != "" {
			return m.openDrive(arg)
		}
	case "h", "help":
		m.help = true
	case "login":
		return tea.ExecProcess(loginCommand(), func(error) tea.Msg { return flashMsg("press F10 to open the new cloud") })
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
	if m.w < 40 || m.h < 12 {
		return "cnc needs a window of at least 40×12"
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
			n := max(0, min(barW, int(pct*float64(barW)))) // rclone's totals can lag behind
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
		left = badge.Background(lipgloss.Color(m.th.Red)).Render(" CONFIRM ") + " " + s.fg.Render(m.question) + s.dim.Render("  y Enter yes · n Esc no")
	case modeChoice:
		left = badge.Background(lipgloss.Color(m.th.Yellow)).Render(" SYNC ") + " " +
			s.accent.Render("1") + s.fg.Render(" two-way, both keep everything   ") +
			s.accent.Render("2") + s.fg.Render(" keep it in the right pane, the left becomes a link   ") + s.dim.Render("Esc cancels")
	default:
		left = badge.Background(lipgloss.Color(m.th.Green)).Render(" NORMAL ")
		if m.pending != "" {
			left += s.dim.Render(" " + m.pending + "…")
		}
		if m.playing != "" {
			left += " " + s.green.Render("▶ "+m.playing) + s.dim.Render(" (X closes)")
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
		{"6", "Move"}, {"7", "Mkdir"}, {"8", "Delete"}, {"9", "Sync"}, {"10", "Drives"}, {"11", "Jobs"}, {"12", "Quit"}}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(s.accent.Bold(true).Render(k[0]) + s.dim.Render(k[1]) + "  ")
	}
	b.WriteString(s.muted.Render("· hjkl  space mark  / filter  : cmd"))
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
		h("/", "filter as you type"), h("F10 D Alt+1/2", "disk or cloud, link one"), h("=", "same folder both sides"), h("T", "terminal here (ssh on SFTP)"),
		h("Ctrl+r", "refresh"), h("F11 w", "background jobs"),
		"",
		title("Commands"),
		h(":cd path", "~/…, /…, icloud:Docs"), h(":mkdir name", "new folder"), h(":sync", "sync now"),
		h(":drive icloud", "pane to a cloud"), h(":login", "link a cloud"), h(":q F12 q", "quit"),
	}
	right := []string{
		title("Files") + s.dim.Render("  marked, else the cursor"),
		h("Space Insert", "mark · * invert · Esc"), h("F5 c yy", "copy to other pane"), h("F6 m", "move to other pane"),
		h("F2 r ⇧F6", "rename"), h("F7 n", "new folder"), h("F8 dd Del", "delete (asks first)"),
		h("Enter o", "open: video/music mpv, photos imv"), h("F3 v F4 e", "view / edit text"), h("X", "close the opened app"),
		h("F9 s", "sync: 1 two-way, 2 keep in right"), h("p / u", "download here / free space"),
		"",
		title("Marks"),
		s.dim.Render("☁ only in the cloud, downloads"), s.dim.Render("  when opened"),
		s.green.Render("✓") + s.dim.Render(" also on this computer"), s.dim.Render("⇅ synced  ↗ kept in the cloud"),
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
			title = map[string]string{"copy": "copying", "move": "moving", "delete": "deleting", "rename": "renaming",
				"sync": "syncing", "upload": "uploading", "check": "checking", "download": "downloading"}[v]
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
	w = max(0, w)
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
		btn("b F11  Background", false)+"   "+btn("Esc  Cancel", true)))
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

// ---------- keep it in the cloud (F9, 2) ----------

// keepMsg: the folder was checked and can be kept in the cloud.
type keepMsg struct{ src, dst Location }

// keepInCloud moves the left folder into the right (cloud) folder, checks
// the copy, and leaves a link in its place. An empty cloud folder takes
// the files itself; otherwise they go into a new folder of the same name
// inside it, so nothing already there ends up in the local folder.
func (m *model) keepInCloud() tea.Cmd {
	src, dst := m.panes[0].loc, m.panes[1].loc
	switch {
	case !src.Local():
		m.say("the left pane must be a folder on this computer")
		return nil
	case dst.Local():
		m.say("the right pane must be a cloud folder")
		return nil
	case !mounted(dst.Remote):
		m.say(dst.Remote + " is not mounted yet: run cnc setup " + dst.Remote)
		return nil
	case src.Path == "/" || src.Path == os.Getenv("HOME"):
		m.say("pick a folder inside your home folder, not " + src.String() + " itself")
		return nil
	}
	if _, linked := cloudOf(src.Path, m.remotes); linked {
		m.say(src.String() + " is already kept in the cloud")
		return nil
	}
	for _, r := range m.remotes {
		if (Location{"", mountDir(r)}).Inside(src) {
			m.say(src.String() + " holds the " + r + " mount: pick a folder inside it")
			return nil
		}
	}
	// A synced folder around it would lose these files on its other side:
	// sync does not follow the link that takes their place.
	if around := TwoWayAround(LoadPairs(), src); around != "" {
		m.say(around + " is synced two-way, and holds or is inside " + src.String() + ": stop that sync first (F9)")
		return nil
	}
	// An earlier try that stopped half way goes on into the same folder,
	// never into a new one inside it.
	if i := findMode(LoadPairs(), "keeping", src.Path); i >= 0 {
		dst = parseSpec(LoadPairs()[i].Path2)
		m.question = fmt.Sprintf("Go on keeping %s in %s (started earlier)? Copy what is missing, check, then delete it here and leave a link?", src, dst)
		m.mode = modeConfirm
		m.onConfirm = m.confirmKeep(src, dst)
		return nil
	}
	right := m.panes[1]
	if right.loading || right.err != "" {
		m.say("wait until the right pane is listed")
		return nil
	}
	if len(right.all) > 0 {
		dst = dst.Join(src.Base())
		for _, e := range right.all {
			if e.Name == src.Base() {
				m.say(dst.String() + " already exists: open it, or an empty folder, in the right pane")
				return nil
			}
		}
	}
	m.question = fmt.Sprintf("Copy everything in %s to %s, check it, then delete it here and leave a link?", src, dst)
	m.mode = modeConfirm
	m.onConfirm = m.confirmKeep(src, dst)
	return nil
}

func (m *model) confirmKeep(src, dst Location) func(*model) tea.Cmd {
	return func(m *model) tea.Cmd {
		m.say("looking through " + src.String() + "…")
		return func() tea.Msg {
			if bad := keepProblems(src.Path); len(bad) > 0 {
				return errMsg{fmt.Errorf("cannot keep it in the cloud, nothing was changed: %s", strings.Join(bad, "; "))}
			}
			return keepMsg{src, dst}
		}
	}
}

// startKeep uploads, checks, and swaps the folder for a link. A record of
// where it goes is kept until the link is in place, so a try that stops
// half way can go on later into the same folder.
func (m *model) startKeep(src, dst Location) tea.Cmd {
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		if findMode(ps, "keeping", src.Path) < 0 {
			ps = append(ps, SyncPair{Path1: src.Path, Path2: dst.Spec(), Mode: "keeping"})
		}
		return ps
	})
	id, err := m.rc.Async("sync/copy", map[string]any{"srcFs": src.Path, "dstFs": dst.fs() + dst.remote(), "createEmptySrcDirs": true})
	m.startJob("upload "+src.String()+" → "+dst.String(), id, err)
	if err != nil {
		return nil
	}
	m.jobs[len(m.jobs)-1].then = func(m *model, ok bool, _ JobStatus) tea.Cmd {
		if !ok {
			return func() tea.Msg { return flashMsg("upload failed: nothing was deleted here") }
		}
		id, err := m.rc.Async("operations/check", map[string]any{"srcFs": src.Path, "dstFs": dst.fs() + dst.remote(), "oneWay": true})
		m.startJob("check "+src.String()+" against "+dst.String(), id, err)
		if err != nil {
			return nil
		}
		m.jobs[len(m.jobs)-1].then = func(m *model, ok bool, st JobStatus) tea.Cmd {
			if !ok || (st.Output.Success != nil && !*st.Output.Success) {
				return func() tea.Msg {
					return flashMsg("the cloud copy does not match yet: nothing was deleted here. Try F9 again later")
				}
			}
			return func() tea.Msg {
				if err := swapToLink(src, dst); err != nil {
					return errMsg{err}
				}
				UpdatePairs(func(ps []SyncPair) []SyncPair {
					if i := findMode(ps, "keeping", src.Path); i >= 0 {
						ps = append(ps[:i], ps[i+1:]...)
					}
					return append(ps, SyncPair{Path1: src.Path, Path2: dst.Spec(), Mode: "link", Ready: true, LastRun: time.Now()})
				})
				return doneMsg{text: src.String() + " now lives in " + dst.String() + " · p downloads here, u frees space"}
			}
		}
		return nil
	}
	return nil
}

// cloudFor is where a local entry lives in the cloud: inside a folder kept
// there, or a link to one.
func (m *model) cloudFor(p *panel, e Entry) (Location, bool) {
	if !p.loc.Local() {
		return p.loc.Join(e.Name), true
	}
	if c, ok := cloudOf(p.loc.Path, m.remotes); ok {
		return c.Join(e.Name), true
	}
	if e.Link {
		return cloudOf(p.loc.Join(e.Name).Path, m.remotes)
	}
	return Location{}, false
}

// pin downloads the marked files (or the one under the cursor) so they
// stay on this computer.
func (m *model) pin() tea.Cmd {
	p := m.pane()
	var paths []string
	var names []Entry
	for _, e := range p.targets() {
		c, ok := m.cloudFor(p, e)
		if !ok {
			continue // a real local file: already here
		}
		if !mounted(c.Remote) {
			m.say(c.Remote + " is not mounted: run cnc setup " + c.Remote)
			return nil
		}
		paths = append(paths, c.MountPath())
		names = append(names, e)
	}
	if len(paths) == 0 {
		m.say("nothing to download: these files are already here")
		return nil
	}
	lj := Pin(paths)
	m.jobs = append(m.jobs, &job{verb: "download", desc: "download " + describe(names) + " to this computer", lj: lj})
	m.progress = true
	p.marked = map[string]bool{}
	return nil
}

// unpin frees the downloaded copies, keeping them in the cloud.
func (m *model) unpin() tea.Cmd {
	p := m.pane()
	var items []Location
	var names []Entry
	remote := ""
	for _, e := range p.targets() {
		c, ok := m.cloudFor(p, e)
		if !ok {
			continue
		}
		if remote != "" && c.Remote != remote {
			m.say("free files of one cloud at a time")
			return nil
		}
		remote = c.Remote
		items = append(items, c)
		names = append(names, e)
	}
	if len(items) == 0 {
		m.say("these files are not in a cloud: u frees cloud files only")
		return nil
	}
	m.question = fmt.Sprintf("Free the space of %s on this computer? It stays in %s.", describe(names), remote)
	m.mode = modeConfirm
	m.onConfirm = func(m *model) tea.Cmd {
		p.marked = map[string]bool{}
		return func() tea.Msg {
			if err := Unpin(remote, items); err != nil {
				return errMsg{err}
			}
			time.Sleep(1500 * time.Millisecond) // the mount comes back
			return doneMsg{text: "freed: the files stay in the cloud"}
		}
	}
	return nil
}
