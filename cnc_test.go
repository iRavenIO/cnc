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
	rc, err := StartRC()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rc.Close)
	return rc, cloud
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
	if on, err := ToggleSync(Location{"", local}, Location{"fake", ""}); !on || err != nil {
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
	if on, _ := ToggleSync(Location{"", local}, Location{"fake", ""}); on || len(LoadPairs()) != 0 {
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
	if on, err := ToggleSync(a, b); !on || err != nil {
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
	want := []string{"ssh", "-t", "-p", "2222", "zero@zero2w", `cd 'srv/it'\''s here' 2>/dev/null; exec "$SHELL" -l`}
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
	if p := tempCopyPath(Location{"icloud", "Movies/a.mp4"}); !strings.HasSuffix(p, filepath.Join("cnc", "icloud", "Movies", "a.mp4")) {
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
