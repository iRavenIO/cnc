package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// A fake cloud: an rclone alias remote over a temporary folder, in a
// throwaway rclone config, so the real one is never touched.
func fakeCloud(t *testing.T) (*RC, string) {
	t.Helper()
	cloud := t.TempDir()
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	os.WriteFile(conf, []byte("[fake]\ntype = alias\nremote = "+cloud+"\n"), 0o600)
	t.Setenv("RCLONE_CONFIG", conf)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // never the real sync.json
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	rc, err := StartRC()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rc.Close)
	return rc, cloud
}

// testModel is a commander with both panes listed, as after start.
func testModel(t *testing.T, rc *RC, left, right Location) model {
	t.Helper()
	m := newModel(rc, left, right)
	m.w, m.h = 120, 40
	for i := range m.panes {
		es, err := List(rc, m.panes[i].loc)
		if err != nil {
			t.Fatal(err)
		}
		m.panes[i].setEntries(es)
	}
	return m
}

func key(m model, k string) (model, tea.Cmd) {
	var msg tea.KeyMsg
	switch k {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	next, cmd := m.Update(msg)
	return next.(model), cmd
}

// waitJobs waits for every rclone job the model started.
func waitJobs(t *testing.T, m model) {
	t.Helper()
	for _, j := range m.jobs {
		if j.lj == nil {
			wait(t, m.rc, j.id, nil)
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wait(t *testing.T, rc *RC, id int64, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		st, _, err := rc.Job(id)
		if err != nil {
			t.Fatal(err)
		}
		if st.Finished {
			if !st.Success {
				t.Fatalf("job failed: %s", st.Error)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("job did not finish")
}

func TestCloudRoundTrip(t *testing.T) {
	rc, cloud := fakeCloud(t)
	if rs := rc.Remotes(); len(rs) != 1 || rs[0] != "fake" {
		t.Fatalf("remotes: %v", rs)
	}
	local := t.TempDir()
	os.WriteFile(filepath.Join(local, "note.txt"), []byte("hello"), 0o644)
	os.MkdirAll(filepath.Join(local, "photos", "2026"), 0o755)
	os.WriteFile(filepath.Join(local, "photos", "2026", "a.jpg"), []byte("jpeg"), 0o644)
	here, there := Location{"", local}, Location{"fake", ""}

	id, err := Copy(rc, here.Join("note.txt"), false, there)
	wait(t, rc, id, err)
	id, err = Copy(rc, here.Join("photos"), true, there)
	wait(t, rc, id, err)
	if b, _ := os.ReadFile(filepath.Join(cloud, "photos", "2026", "a.jpg")); string(b) != "jpeg" {
		t.Fatal("folder copy did not reach the cloud")
	}

	es, err := List(rc, there)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 || !es[0].Dir || es[0].Name != "photos" || es[1].Name != "note.txt" || es[1].Size != 5 {
		t.Fatalf("cloud listing (folders first): %+v", es)
	}

	if err := Mkdir(rc, there.Join("docs")); err != nil {
		t.Fatal(err)
	}
	id, err = Move(rc, there.Join("note.txt"), false, there.Join("docs"), false)
	wait(t, rc, id, err)
	id, err = Move(rc, there.Join("docs").Join("note.txt"), false, there.Join("docs").Join("renamed.txt"), true)
	wait(t, rc, id, err)
	if _, err := os.Stat(filepath.Join(cloud, "docs", "renamed.txt")); err != nil {
		t.Fatal("move + rename in the cloud failed")
	}

	id, err = Copy(rc, there.Join("docs"), true, here)
	wait(t, rc, id, err)
	if b, _ := os.ReadFile(filepath.Join(local, "docs", "renamed.txt")); string(b) != "hello" {
		t.Fatal("download of a folder failed")
	}

	id, err = Delete(rc, there.Join("photos"), true)
	wait(t, rc, id, err)
	if _, err := os.Stat(filepath.Join(cloud, "photos")); !os.IsNotExist(err) {
		t.Fatal("folder delete in the cloud failed")
	}
}

func TestTwoWaySync(t *testing.T) {
	_, cloud := fakeCloud(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	local := t.TempDir()
	os.WriteFile(filepath.Join(local, "from-pc.txt"), []byte("pc"), 0o644)
	os.WriteFile(filepath.Join(cloud, "from-cloud.txt"), []byte("cloud"), 0o644)
	if on, _, err := ToggleSync(Location{"", local}, Location{"fake", ""}); !on || err != nil {
		t.Fatalf("toggle: %v %v", on, err)
	}
	if err := RunSync(func(string) {}); err != nil {
		t.Fatalf("first sync: %v (%s)", err, LoadPairs()[0].LastErr)
	}
	if _, err := os.Stat(filepath.Join(cloud, "from-pc.txt")); err != nil {
		t.Fatal("local file did not reach the cloud")
	}
	if _, err := os.Stat(filepath.Join(local, "from-cloud.txt")); err != nil {
		t.Fatal("cloud file did not reach the computer")
	}
	// A later change on the cloud side comes back on the next run.
	os.WriteFile(filepath.Join(cloud, "later.txt"), []byte("new"), 0o644)
	if err := RunSync(func(string) {}); err != nil {
		t.Fatalf("second sync: %v (%s)", err, LoadPairs()[0].LastErr)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "later.txt")); string(b) != "new" {
		t.Fatal("cloud change did not sync back")
	}
	if on, _, _ := ToggleSync(Location{"", local}, Location{"fake", ""}); on || len(LoadPairs()) != 0 {
		t.Fatal("toggle again should stop syncing")
	}
}

func TestLocations(t *testing.T) {
	l := parseLoc("icloud:Documents/Work/", "/x")
	if l.Remote != "icloud" || l.Path != "Documents/Work" || l.String() != "icloud:/Documents/Work" {
		t.Fatalf("parse remote: %+v %s", l, l)
	}
	if p := l.Parent(); p.Path != "Documents" || p.Parent().Path != "" || p.Parent().Parent().Path != "" {
		t.Fatal("parent of cloud paths")
	}
	if got := parseLoc("sub/dir", "/home/k").Path; got != "/home/k/sub/dir" {
		t.Fatalf("relative local: %s", got)
	}
	if l.fs() != "icloud:" || (Location{"", "/a/b"}).fs()+(Location{"", "/a/b"}).remote() != "/a/b" {
		t.Fatal("rclone names")
	}
}

func TestFriendlyErrors(t *testing.T) {
	raw := `validate2FACode failed: HTTP error 400 (400 ) returned body: "{\n  \"service_errors\" : [ {\n    \"code\" : \"-21669\",\n    \"title\" : \"Incorrect Verification Code\",\n    \"message\" : \"Incorrect verification code.\",\n    \"suppressDismissal\" : false\n  } ],\n  \"hasError\" : true\n}"`
	if got := friendly(raw); got != "That code was wrong or has expired. Use the newest code from your phone." {
		t.Fatalf("friendly: %q", got)
	}
	if got := friendly("plain error"); got != "plain error" {
		t.Fatalf("plain: %q", got)
	}
}

func TestFindProvider(t *testing.T) {
	if p, ok := findProvider("s3"); !ok || p.typ != "s3" || p.label == "s3" {
		t.Fatal("known provider by name")
	}
	if p, ok := findProvider("gdrive"); !ok || p.typ != "drive" {
		t.Fatal("google drive by its cnc name")
	}
	if p, ok := findProvider("webdav"); !ok || p.typ != "webdav" {
		t.Fatal("any rclone type")
	}
	if _, ok := findProvider(""); ok {
		t.Fatal("no argument should ask")
	}
}

func TestSyncJobBetweenTwoClouds(t *testing.T) {
	cloudA := t.TempDir()
	cloudB := t.TempDir()
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	os.WriteFile(conf, []byte("[one]\ntype = alias\nremote = "+cloudA+"\n[two]\ntype = alias\nremote = "+cloudB+"\n"), 0o600)
	t.Setenv("RCLONE_CONFIG", conf)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rc, err := StartRC()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if ty := rc.Types(); ty["one"] != "alias" || ty["two"] != "alias" {
		t.Fatalf("types: %v", ty)
	}
	os.WriteFile(filepath.Join(cloudA, "a.txt"), []byte("A"), 0o644)
	os.WriteFile(filepath.Join(cloudB, "b.txt"), []byte("B"), 0o644)
	a, b := Location{"one", ""}, Location{"two", ""}
	if on, _, err := ToggleSync(a, b); !on || err != nil {
		t.Fatal("toggle")
	}
	p := LoadPairs()[0]
	id, err := StartSync(rc, p)
	wait(t, rc, id, err)
	MarkSynced(p.Path1, p.Path2, nil)
	if _, err := os.Stat(filepath.Join(cloudB, "a.txt")); err != nil {
		t.Fatal("cloud one -> two")
	}
	if _, err := os.Stat(filepath.Join(cloudA, "b.txt")); err != nil {
		t.Fatal("cloud two -> one")
	}
	if !LoadPairs()[0].Ready {
		t.Fatal("pair should be ready after the first run")
	}
	// Second run, no resync, picks up a new file.
	os.WriteFile(filepath.Join(cloudB, "c.txt"), []byte("C"), 0o644)
	id, err = StartSync(rc, LoadPairs()[0])
	wait(t, rc, id, err)
	if _, err := os.Stat(filepath.Join(cloudA, "c.txt")); err != nil {
		t.Fatal("second run")
	}
	if FindPair(LoadPairs(), b, a) != 0 || FindPair(LoadPairs(), a, Location{}) != 0 {
		t.Fatal("pair lookup in either order")
	}
}

func TestCloudOfAndCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	os.MkdirAll(filepath.Join(home, "iCloud", "Backup"), 0o755)
	os.Symlink(filepath.Join(home, "iCloud", "Backup"), filepath.Join(home, "Backup"))
	c, ok := cloudOf(filepath.Join(home, "Backup"), []string{"s3", "icloud"})
	if !ok || c.Remote != "icloud" || c.Path != "Backup" {
		t.Fatalf("link into the mount: %+v %v", c, ok)
	}
	if _, ok := cloudOf(home, []string{"icloud"}); ok {
		t.Fatal("home is not in a cloud")
	}
	os.MkdirAll(vfsCacheDir(c), 0o755)
	os.WriteFile(filepath.Join(vfsCacheDir(c), "a.jpg"), []byte("x"), 0o644)
	got := cachedIn(c, []string{"a.jpg", "b.jpg"})
	if !got["a.jpg"] || got["b.jpg"] {
		t.Fatalf("cached: %v", got)
	}
}

func TestSwapToLinkNeedsMount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "keep.txt"), []byte("x"), 0o644)
	if err := swapToLink(Location{"", src}, Location{"icloud", "Backup"}); err == nil {
		t.Fatal("without a mount nothing may be deleted")
	}
	if b, _ := os.ReadFile(filepath.Join(src, "keep.txt")); string(b) != "x" {
		t.Fatal("the local files must be untouched")
	}
}

func TestTerminalCommand(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	os.WriteFile(conf, []byte("[box]\ntype = sftp\nhost = zero2w\nuser = zero\nport = 2222\n[bucket]\ntype = s3\nprovider = Minio\n"), 0o600)
	t.Setenv("RCLONE_CONFIG", conf)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	rc, err := StartRC()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	argv, err := terminalCommand(rc, Location{"box", "srv/it's here"})
	want := []string{"ssh", "-t", "-p", "2222", "--", "zero@zero2w", `cd 'srv/it'\''s here' 2>/dev/null; exec "${SHELL:-sh}" -l`}
	if err != nil || strings.Join(argv, "|") != strings.Join(want, "|") {
		t.Fatalf("sftp: %q %v", argv, err)
	}
	argv, _ = terminalCommand(rc, Location{"", "/tmp/a b"})
	if argv[0] != "sh" || !strings.Contains(argv[2], "cd '/tmp/a b'") {
		t.Fatalf("local: %q", argv)
	}
	if _, err := terminalCommand(rc, Location{"bucket", "x"}); err == nil {
		t.Fatal("an unmounted S3 bucket has no shell")
	}
}

func TestKindsAndApps(t *testing.T) {
	for name, want := range map[string]fileKind{"a.MP4": kindVideo, "b.flac": kindAudio, "c.HEIC": kindImage, "d.md": kindText, "e.pdf": kindPDF, "f.zip": kindOther} {
		if got := kindOf(name); got != want {
			t.Errorf("kindOf(%s) = %v, want %v", name, got, want)
		}
	}
	dir := t.TempDir()
	for _, n := range []string{"b.jpg", "a.png", "notes.txt", "c.webp"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	if got := siblingsOfKind(filepath.Join(dir, "b.jpg"), kindImage); len(got) != 3 || filepath.Base(got[0]) != "a.png" {
		t.Fatalf("siblings: %v", got)
	}
	if argv := appCommand("/x/movie.mkv", kindVideo); argv[0] != "mpv" || argv[len(argv)-1] != "/x/movie.mkv" {
		t.Fatalf("video: %v", argv)
	}
	if argv := appCommand("/x/doc.zip", kindOther); argv[0] != "xdg-open" {
		t.Fatalf("other: %v", argv)
	}
	if p := tempCopyPath(Location{"icloud", "Movies/a.mp4"}); !strings.HasSuffix(p, filepath.Join("cnc", "open", "icloud", "Movies", "a.mp4")) {
		t.Fatalf("temp path: %s", p)
	}
}

func TestLaunchIsSilentAndDetached(t *testing.T) {
	cmd, err := launch([]string{"sh", "-c", "echo should-not-show; sleep 0.2"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatal("the app must run in its own session")
	}
	if f, ok := cmd.Stdout.(*os.File); !ok || f.Name() != os.DevNull {
		t.Fatal("the app's output must not reach cnc's screen")
	}
}

// F10 picks a disk or cloud, F11 shows and hides the background jobs,
// F12 quits.
func TestFunctionKeys(t *testing.T) {
	rc, _ := fakeCloud(t)
	m := newModel(rc, Location{Path: t.TempDir()}, Location{Path: t.TempDir()})
	press := func(m model, key tea.KeyType) (model, tea.Cmd) {
		next, cmd := m.Update(tea.KeyMsg{Type: key})
		return next.(model), cmd
	}

	m, _ = press(m, tea.KeyF10)
	if m.mode != modeDrives {
		t.Fatal("F10 should open the drive picker")
	}
	m, _ = press(m, tea.KeyF10)
	if m.mode != modeNormal {
		t.Fatal("F10 again should close it")
	}

	m, _ = press(m, tea.KeyF11)
	if m.progress || m.flash != "no background jobs" {
		t.Fatalf("F11 with nothing running: progress=%v flash=%q", m.progress, m.flash)
	}
	m.jobs = []*job{{verb: "copy"}}
	m, _ = press(m, tea.KeyF11)
	if !m.progress {
		t.Fatal("F11 should show the running job")
	}
	m, _ = press(m, tea.KeyF11)
	if m.progress || m.running() != 1 {
		t.Fatal("F11 again should hide it and leave the job running")
	}

	m.jobs = nil
	if _, cmd := press(m, tea.KeyF12); cmd == nil {
		t.Fatal("F12 should quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("F12 should quit")
	}
	if _, cmd := press(m, tea.KeyF10); cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("F10 must not quit any more")
		}
	}
}

// F8 on a link (a folder kept in the cloud) removes only the link: the
// folder it points to, with everything in it, stays.
func TestDeleteLinkKeepsTarget(t *testing.T) {
	rc, _ := fakeCloud(t)
	target := t.TempDir()
	os.WriteFile(filepath.Join(target, "precious.txt"), []byte("x"), 0o644)
	dir := t.TempDir()
	link := filepath.Join(dir, "Docs")
	os.Symlink(target, link)
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		return append(ps, SyncPair{Path1: link, Path2: "icloud:Docs", Mode: "link"})
	})
	m := testModel(t, rc, Location{"", dir}, Location{"", t.TempDir()})
	if e := m.pane().current(); !e.Link || !e.Dir {
		t.Fatalf("the link should be listed as a linked folder: %+v", e)
	}
	m.deleteMarked()
	if m.mode != modeConfirm || !strings.Contains(m.question, "link") {
		t.Fatalf("question: %q", m.question)
	}
	m, _ = key(m, "y")
	waitJobs(t, m)
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("the link should be gone")
	}
	if read(t, filepath.Join(target, "precious.txt")) != "x" {
		t.Fatal("the folder the link points to must be untouched")
	}
	if FindLink(LoadPairs(), link) >= 0 {
		t.Fatal("the link record should be gone too")
	}
}

// Inside a folder that lives in the cloud, F8 says it deletes from the cloud.
func TestDeleteInCloudFolderSaysCloud(t *testing.T) {
	rc, _ := fakeCloud(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	inMount := filepath.Join(home, "fake", "Docs")
	os.MkdirAll(inMount, 0o755)
	os.WriteFile(filepath.Join(inMount, "a.txt"), []byte("x"), 0o644)
	m := testModel(t, rc, Location{"", inMount}, Location{"", home})
	m.deleteMarked()
	if !strings.Contains(m.question, "from fake") {
		t.Fatalf("question: %q", m.question)
	}
}

// Copy, move and rename ask before replacing a file that is already there.
func TestNoSilentOverwrite(t *testing.T) {
	rc, _ := fakeCloud(t)
	left, right := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(left, "a.txt"), []byte("new"), 0o644)
	os.WriteFile(filepath.Join(left, "b.txt"), []byte("bee"), 0o644)
	os.WriteFile(filepath.Join(right, "a.txt"), []byte("old"), 0o644)
	m := testModel(t, rc, Location{"", left}, Location{"", right})

	m.copyMarked() // cursor on a.txt
	if m.mode != modeConfirm || !strings.Contains(m.question, "replaced") {
		t.Fatalf("copy over an existing file must ask: mode %v %q", m.mode, m.question)
	}
	m, _ = key(m, "n")
	if len(m.jobs) != 0 || read(t, filepath.Join(right, "a.txt")) != "old" {
		t.Fatal("n must leave the file alone")
	}
	m.copyMarked()
	m, _ = key(m, "y")
	waitJobs(t, m)
	if read(t, filepath.Join(right, "a.txt")) != "new" {
		t.Fatalf("y replaces it: jobs %d %+v mode %v flash %q", len(m.jobs), m.jobs, m.mode, m.flash)
	}

	// A confirmed replace by a move really replaces, even when rclone
	// would call the two files the same (same size and time).
	os.WriteFile(filepath.Join(left, "m.txt"), []byte("NEW"), 0o644)
	os.WriteFile(filepath.Join(right, "m.txt"), []byte("OLD"), 0o644)
	now := time.Now()
	os.Chtimes(filepath.Join(left, "m.txt"), now, now)
	os.Chtimes(filepath.Join(right, "m.txt"), now, now)
	m = testModel(t, rc, Location{"", left}, Location{"", right})
	m.pane().selectName("m.txt")
	m.moveMarked()
	m, _ = key(m, "y")
	waitJobs(t, m)
	if read(t, filepath.Join(right, "m.txt")) != "NEW" {
		t.Fatal("a confirmed move must replace the old file, not just delete the new one")
	}
	m.jobs = nil

	// Rename a.txt to b.txt, which exists.
	m.pane().selectName("a.txt")
	m.rename()
	m.onInput(&m, "b.txt")
	if m.mode != modeConfirm || !strings.Contains(m.question, "already exists") {
		t.Fatalf("rename onto an existing name must ask: %q", m.question)
	}
	m, _ = key(m, "esc")
	if read(t, filepath.Join(left, "b.txt")) != "bee" {
		t.Fatal("b.txt must survive a cancelled rename")
	}

	// No clash: copies at once.
	m.pane().selectName("b.txt")
	m.mode = modeNormal
	m.jobs = nil
	m.copyMarked()
	if m.mode == modeConfirm || len(m.jobs) != 1 {
		t.Fatal("a copy with no clash needs no question")
	}
	waitJobs(t, m)
}

func TestNoCopyIntoItself(t *testing.T) {
	rc, _ := fakeCloud(t)
	left := t.TempDir()
	os.MkdirAll(filepath.Join(left, "a", "b"), 0o755)
	m := testModel(t, rc, Location{"", left}, Location{"", filepath.Join(left, "a", "b")})
	m.copyMarked()
	if len(m.jobs) != 0 || !strings.Contains(m.flash, "inside itself") {
		t.Fatalf("copying a folder into itself must be refused: %q", m.flash)
	}
	if !(Location{"", "/a/b"}).Inside(Location{"", "/a"}) || (Location{"", "/ab"}).Inside(Location{"", "/a"}) ||
		!(Location{"x", "a/b"}).Inside(Location{"x", ""}) || (Location{"y", "a"}).Inside(Location{"x", "a"}) {
		t.Fatal("Inside")
	}
}

// G in an empty folder, then going up, used to crash on index -1.
func TestEmptyFolderDoesNotCrash(t *testing.T) {
	rc, _ := fakeCloud(t)
	parent := t.TempDir()
	empty := filepath.Join(parent, "empty")
	os.MkdirAll(empty, 0o755)
	os.WriteFile(filepath.Join(parent, "z.txt"), nil, 0o644)
	m := testModel(t, rc, Location{"", empty}, Location{"", parent})
	m, _ = key(m, "G")
	_ = m.View()
	if m.pane().cursor != 0 || m.pane().top != 0 {
		t.Fatalf("cursor %d top %d", m.pane().cursor, m.pane().top)
	}
	m.goUp(m.active)
	es, _ := List(rc, m.pane().loc)
	m.pane().setEntries(es)
	_ = m.View()
}

// Quitting with jobs running asks first.
func TestQuitAsksWhileRunning(t *testing.T) {
	rc, _ := fakeCloud(t)
	m := testModel(t, rc, Location{"", t.TempDir()}, Location{"", t.TempDir()})
	m.jobs = []*job{{verb: "copy"}}
	m, cmd := key(m, "q")
	if cmd != nil || m.mode != modeConfirm || !strings.Contains(m.question, "still running") {
		t.Fatalf("q with a running job must ask: %q", m.question)
	}
	m, _ = key(m, "n")
	m.jobs = nil
	if _, cmd := key(m, "q"); cmd == nil {
		t.Fatal("q with nothing running quits")
	}
}

// Free space (u) never drops changes that are not uploaded yet.
func TestDirtyCacheIsNeverFreed(t *testing.T) {
	meta := t.TempDir()
	os.MkdirAll(filepath.Join(meta, "sub"), 0o755)
	os.WriteFile(filepath.Join(meta, "clean.txt"), []byte(`{"Dirty":false}`), 0o600)
	if f := dirtyIn(meta); f != "" {
		t.Fatalf("clean: %q", f)
	}
	os.WriteFile(filepath.Join(meta, "sub", "edited.txt"), []byte(`{"ModTime":"2026-01-01T00:00:00Z","Dirty":true}`), 0o600)
	if f := dirtyIn(meta); f != "edited.txt" {
		t.Fatalf("dirty file not found: %q", f)
	}
	if f := dirtyIn(filepath.Join(meta, "sub", "edited.txt")); f != "edited.txt" {
		t.Fatal("a single file item")
	}
	if f := dirtyIn(filepath.Join(meta, "missing")); f != "" {
		t.Fatal("nothing cached is not dirty")
	}
}

// Keeping a folder in the cloud refuses links inside it (rclone would skip
// them and they would be deleted), and the swap checks the files again.
func TestKeepInCloudGuards(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "a.txt"), []byte("aa"), 0o644)
	if bad := keepProblems(dir); len(bad) != 0 {
		t.Fatalf("clean folder: %v", bad)
	}
	os.Symlink("/etc", filepath.Join(dir, "sub", "etc"))
	if bad := keepProblems(dir); len(bad) != 1 || !strings.Contains(bad[0], "link") {
		t.Fatalf("link inside: %v", bad)
	}
	os.Remove(filepath.Join(dir, "sub", "etc"))

	mount := t.TempDir()
	if err := sameFiles(dir, mount); err == nil {
		t.Fatal("a file missing in the cloud must be noticed")
	}
	os.MkdirAll(filepath.Join(mount, "sub"), 0o755)
	os.WriteFile(filepath.Join(mount, "sub", "a.txt"), []byte("a"), 0o644)
	if err := sameFiles(dir, mount); err == nil {
		t.Fatal("a size mismatch must be noticed")
	}
	os.WriteFile(filepath.Join(mount, "sub", "a.txt"), []byte("aa"), 0o644)
	if err := sameFiles(dir, mount); err != nil {
		t.Fatal(err)
	}
}

// A pair stopped while a sync runs stays stopped; links are not two-way pairs.
func TestPairsAreNotResurrected(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := Location{"", "/x"}, Location{"fake", "y"}
	if on, _, _ := ToggleSync(a, b); !on {
		t.Fatal("on")
	}
	if on, _, _ := ToggleSync(a, b); on {
		t.Fatal("off")
	}
	MarkSynced(a.Spec(), b.Spec(), nil) // a run that started before the stop
	if len(LoadPairs()) != 0 {
		t.Fatal("a stopped pair came back")
	}
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		return append(ps, SyncPair{Path1: "/x", Path2: "fake:y", Mode: "link"})
	})
	if FindPair(LoadPairs(), a, b) >= 0 || FindPair(LoadPairs(), a, Location{}) >= 0 {
		t.Fatal("a folder kept in the cloud is not a two-way pair")
	}
	if FindLink(LoadPairs(), "/x") != 0 {
		t.Fatal("FindLink")
	}
	if parseSpec("fake:y") != b || parseSpec("/x") != a {
		t.Fatal("parseSpec")
	}
}

// Without a runtime directory the socket goes into a fresh private folder,
// never a guessable name in /tmp.
func TestSocketIsPrivate(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	os.WriteFile(conf, nil, 0o600)
	t.Setenv("RCLONE_CONFIG", conf)
	for _, rt := range []string{"", "open"} {
		if rt == "open" {
			rt = t.TempDir()
			os.Chmod(rt, 0o777)
		}
		t.Setenv("XDG_RUNTIME_DIR", rt)
		rc, err := StartRC()
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(rc.sock)
		st, _ := os.Stat(dir)
		if dir == rt || st.Mode().Perm() != 0o700 {
			t.Fatalf("socket dir %s %v", dir, st.Mode())
		}
		rc.Close()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("the private folder is removed on close")
		}
	}
}

// Editing a cloud file that is not mounted: the changed copy is uploaded.
func TestEditedCloudFileIsUploaded(t *testing.T) {
	rc, cloud := fakeCloud(t)
	os.WriteFile(filepath.Join(cloud, "notes.txt"), []byte("one\n"), 0o644)
	t.Setenv("VISUAL", "true")
	m := testModel(t, rc, Location{"fake", ""}, Location{"", t.TempDir()})
	m.openWith(editor())
	if len(m.jobs) != 1 {
		t.Fatal("the file is downloaded first")
	}
	waitJobs(t, m)
	msg := m.jobs[0].then(&m, true, JobStatus{})()
	ex, ok := msg.(execMsg)
	if !ok || ex.upload == nil || *ex.upload != (Location{"fake", "notes.txt"}) {
		t.Fatalf("the editor must know where the file goes back: %#v", msg)
	}
	if !strings.HasPrefix(ex.path, os.Getenv("XDG_CACHE_HOME")) {
		t.Fatalf("downloads go to the disk cache, not /tmp: %s", ex.path)
	}
	// What the editor does:
	os.WriteFile(ex.path, []byte("one\ntwo\n"), 0o600)
	m.jobs = nil
	next, _ := m.Update(editedMsg{ex.path, *ex.upload})
	m = next.(model)
	waitJobs(t, m)
	if read(t, filepath.Join(cloud, "notes.txt")) != "one\ntwo\n" {
		t.Fatal("the edit did not reach the cloud")
	}
	if !haveTempCopy(Location{"fake", "notes.txt"}, 8, statTime(t, filepath.Join(cloud, "notes.txt"))) {
		t.Fatal("after the upload the copy is current")
	}
	if haveTempCopy(Location{"fake", "notes.txt"}, 8, time.Now().Add(-time.Hour)) {
		t.Fatal("a copy older or newer than the cloud file is not reused")
	}
}

func statTime(t *testing.T, p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime()
}

// Moving a link moves the link itself, and its record follows.
func TestMoveLink(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	target, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(target, "f"), []byte("x"), 0o644)
	from, to := filepath.Join(a, "Docs"), filepath.Join(b, "Docs")
	os.Symlink(target, from)
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		return append(ps, SyncPair{Path1: from, Path2: "c:Docs", Mode: "link"})
	})
	if err := moveLink(from, to); err != nil {
		t.Fatal(err)
	}
	if !isLink(to) || read(t, filepath.Join(to, "f")) != "x" || FindLink(LoadPairs(), to) != 0 {
		t.Fatal("link moved with its record")
	}
	if err := moveLink(to, to); err == nil {
		t.Fatal("never onto an existing name")
	}
}

func TestUnitQuotingAndLoginErrors(t *testing.T) {
	if got := unitArg(`/home/me/My "Drive" 100%`); got != `"/home/me/My \"Drive\" 100%%"` {
		t.Fatalf("unitArg: %s", got)
	}
	if friendlyFor("sftp", "invalid user or password") != "invalid user or password" {
		t.Fatal("only iCloud errors blame Apple")
	}
	if friendlyFor("iclouddrive", "invalid password") != appleRejected {
		t.Fatal("iCloud")
	}
}

// Both panes showing the same files by different ways (a link into the
// cloud's folder, the cloud itself): move and copy are refused, since
// "replacing" a file by itself deletes it.
func TestSameFolderByAnotherWay(t *testing.T) {
	// The fake cloud's folder sits where its mount would: ~/fake.
	home := t.TempDir()
	t.Setenv("HOME", home)
	cloud := filepath.Join(home, "fake")
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	os.WriteFile(conf, []byte("[fake]\ntype = alias\nremote = "+cloud+"\n"), 0o600)
	t.Setenv("RCLONE_CONFIG", conf)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	rc, err := StartRC()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	os.MkdirAll(filepath.Join(cloud, "Docs"), 0o755)
	os.WriteFile(filepath.Join(cloud, "Docs", "f.txt"), []byte("only copy"), 0o644)
	link := filepath.Join(home, "Docs")
	os.Symlink(filepath.Join(home, "fake", "Docs"), link)
	m := testModel(t, rc, Location{"", link}, Location{"fake", "Docs"})
	for _, op := range []func() tea.Cmd{m.moveMarked, m.copyMarked} {
		m.flash = ""
		op()
		if m.mode == modeConfirm || len(m.jobs) != 0 || !strings.Contains(m.flash, "same folder") {
			t.Fatalf("must refuse: mode %v flash %q", m.mode, m.flash)
		}
	}
	m.toggleSync()
	if m.mode == modeConfirm {
		t.Fatal("syncing a folder with itself must be refused")
	}
	if read(t, filepath.Join(cloud, "Docs", "f.txt")) != "only copy" {
		t.Fatal("the file must survive")
	}
}

// A folder that holds a mount is never deleted or moved as a whole.
func TestMountFolderIsNotDeleted(t *testing.T) {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		t.Skip("no /proc")
	}
	var mp string
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[1] != "/" && !strings.Contains(f[1], `\`) {
			mp = f[1]
			break
		}
	}
	if mp == "" {
		t.Skip("no mount to test with")
	}
	if holdsMount(mp) != mp || holdsMount(filepath.Dir(mp)) == "" {
		t.Fatalf("holdsMount(%s)", mp)
	}
	if holdsMount(t.TempDir()) != "" && holdsMount(t.TempDir()) == "" {
		t.Fatal("unreachable")
	}
	rc, _ := fakeCloud(t)
	m := testModel(t, rc, Location{"", filepath.Dir(mp)}, Location{"", t.TempDir()})
	m.pane().selectName(filepath.Base(mp))
	m.deleteMarked()
	if m.mode == modeConfirm || !strings.Contains(m.flash, "mounted") {
		t.Fatalf("deleting a mount folder must be refused: %q", m.flash)
	}
	m.moveMarked()
	if m.mode == modeConfirm {
		t.Fatal("moving a mount folder must be refused")
	}
}

// Keep in the cloud is refused inside (or around) a two-way synced folder.
func TestKeepRefusedInsideSyncedFolder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ToggleSync(Location{"", "/home/me/Sync"}, Location{"gdrive", "Sync"})
	if TwoWayAround(LoadPairs(), Location{"", "/home/me/Sync/Docs"}) == "" {
		t.Fatal("inside a synced folder")
	}
	if TwoWayAround(LoadPairs(), Location{"", "/home/me"}) == "" {
		t.Fatal("around a synced folder")
	}
	if TwoWayAround(LoadPairs(), Location{"", "/home/me/Other"}) != "" {
		t.Fatal("unrelated folder")
	}
}

// A keep that stopped half way goes on into the same cloud folder.
func TestKeepResumesSameDestination(t *testing.T) {
	rc, _ := fakeCloud(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, "Docs")
	os.MkdirAll(src, 0o755)
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		return append(ps, SyncPair{Path1: src, Path2: "fake:Box", Mode: "keeping"})
	})
	if FindPair(LoadPairs(), Location{"", src}, Location{}) >= 0 {
		t.Fatal("a keep under way is not a two-way pair")
	}
	if findMode(LoadPairs(), "keeping", src) != 0 {
		t.Fatal("the record of where it goes is found again")
	}
	_ = rc
}

func TestTinyWindowDoesNotCrash(t *testing.T) {
	rc, _ := fakeCloud(t)
	m := testModel(t, rc, Location{"", t.TempDir()}, Location{"", t.TempDir()})
	m.jobs = []*job{{verb: "copy", stats: Stats{Bytes: 300, TotalBytes: 100}}}
	m.progress = true
	for _, w := range []int{1, 13, 39, 41, 120} {
		m.w, m.h = w, 30
		_ = m.View()
	}
}
