package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The rc wrapper: plain calls, errors, async jobs and stopping one.
func TestRCCallAsyncAndStop(t *testing.T) {
	rc, cloud := fakeCloud(t)
	if err := rc.Call("rc/noop", map[string]any{"a": 1}, nil); err != nil {
		t.Fatal(err)
	}
	var out struct{ Remotes []string }
	if err := rc.Call("config/listremotes", nil, &out); err != nil || len(out.Remotes) != 1 || out.Remotes[0] != "fake" {
		t.Fatalf("remotes: %v %v", out.Remotes, err)
	}
	if got := rc.Types()["fake"]; got != "alias" {
		t.Fatalf("types: %q", got)
	}
	err := rc.Call("no/such/method", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no/such/method") {
		t.Fatalf("unknown method: %v", err)
	}
	if err := rc.Call("operations/list", map[string]any{"fs": "nowhere:", "remote": ""}, nil); err == nil {
		t.Fatal("a missing remote must be an error")
	}

	os.WriteFile(filepath.Join(cloud, "a.txt"), []byte("hello"), 0o644)
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "b.txt"), []byte("b"), 0o644)
	id, err := Copy(rc, Location{"", filepath.Join(src, "b.txt")}, false, Location{"fake", ""})
	wait(t, rc, id, err)
	if read(t, filepath.Join(cloud, "b.txt")) != "b" {
		t.Fatal("async copy")
	}

	// A download that never starts answering, stopped by job/stop.
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer srv.Close()
	defer close(stop)
	id, err = rc.Async("operations/copyurl", map[string]any{"fs": "fake:", "remote": "slow.bin", "url": srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if st, _, _ := rc.Job(id); st.Finished {
		t.Fatal("the download should still be running")
	}
	if err := rc.Stop(id); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		st, _, err := rc.Job(id)
		if err != nil {
			t.Fatal(err)
		}
		if st.Finished {
			if st.Success {
				t.Fatal("a stopped job must not succeed")
			}
			break
		}
		if i > 200 {
			t.Fatal("job did not stop")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// The config file is the usual rclone one, or RCLONE_CONFIG; a later change
// of the variable is followed.
func TestRCFollowsConfigEnv(t *testing.T) {
	for _, name := range []string{"one", "two"} {
		conf := filepath.Join(t.TempDir(), "rclone.conf")
		os.WriteFile(conf, []byte("["+name+"]\ntype = alias\nremote = "+t.TempDir()+"\n"), 0o600)
		t.Setenv("RCLONE_CONFIG", conf)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		rc, err := StartRC()
		if err != nil {
			t.Fatal(err)
		}
		if r := rc.Remotes(); len(r) != 1 || r[0] != name {
			t.Fatalf("%s: remotes %v", name, r)
		}
	}
}

// rclone's cache folder follows os.UserCacheDir, and the paths cnc reads
// the mount's cache from are inside it.
func TestVFSDirsFollowRcloneCache(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("RCLONE_CONFIG", filepath.Join(t.TempDir(), "rclone.conf"))
	if _, err := StartRC(); err != nil {
		t.Fatal(err)
	}
	l := Location{"icloud", "Docs/x"}
	want, _ := os.UserCacheDir()
	if want != cache {
		t.Skip("os.UserCacheDir ignores XDG_CACHE_HOME here")
	}
	if got := vfsCacheDir(l); got != filepath.Join(cache, "rclone", "vfs", "icloud", "Docs", "x") {
		t.Fatalf("vfs: %s", got)
	}
	if got := vfsMetaDir(l); got != filepath.Join(cache, "rclone", "vfsMeta", "icloud", "Docs", "x") {
		t.Fatalf("vfsMeta: %s", got)
	}
}

func TestParseProcMounts(t *testing.T) {
	table := parseProcMounts("rclone /home/me/iCloud fuse.rclone rw,nosuid 0 0\n" +
		"/dev/sda1 / ext4 rw 0 0\n" +
		"rclone /home/me/My\\040Cloud fuse.rclone rw 0 0\n" +
		"tmpfs /home/me/iCloud-old tmpfs rw 0 0\n\nshort\n")
	if len(table) != 4 {
		t.Fatalf("entries: %v", table)
	}
	if !mountedIn(table, "/home/me/iCloud") || !mountedIn(table, "/home/me/My Cloud") {
		t.Fatal("cnc's mounts are found")
	}
	if mountedIn(table, "/home/me/iCloud-old") || mountedIn(table, "/") || mountedIn(table, "/home/me") {
		t.Fatal("other mounts are not ours")
	}
	if holdsMountIn(table, "/home/me") == "" || holdsMountIn(table, "/home/me/iCloud") != "/home/me/iCloud" {
		t.Fatal("a folder around a mount holds it")
	}
	if holdsMountIn(table, "/home/me/iCloud-new") != "" || holdsMountIn(table, "/home/me/iClo") != "" {
		t.Fatal("a name that only starts alike holds nothing")
	}
}

// On a Mac the cloud is rclone's NFS server on localhost.
func TestMountEntryOurs(t *testing.T) {
	for _, c := range []struct {
		e    mountEntry
		want bool
	}{
		{mountEntry{"rclone", "/m", "fuse.rclone"}, true},
		{mountEntry{"localhost:/", "/Users/me/iCloud", "nfs"}, true},
		{mountEntry{"server:/export", "/Users/me/nas", "nfs"}, false},
		{mountEntry{"/dev/disk3s1", "/", "apfs"}, false},
		{mountEntry{"sshfs", "/m", "fuse.sshfs"}, false},
	} {
		if c.e.ours() != c.want {
			t.Fatalf("%+v ours = %v", c.e, !c.want)
		}
	}
}

func TestSystemdUnits(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	u := mountUnitText("icloud", "/home/me/My Apps/cnc", "/usr/bin/fusermount3")
	for _, want := range []string{
		`ExecStart="/home/me/My Apps/cnc" mount "icloud"`,
		`ExecStartPre=-"/usr/bin/fusermount3" -uz "/home/me/iCloud"`,
		"Type=notify", "Description=cnc: icloud mounted at /home/me/iCloud",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("unit lacks %q:\n%s", want, u)
		}
	}
	if strings.Contains(u, "rclone mount") || strings.Contains(u, "--vfs") {
		t.Fatal("the unit runs cnc, not an rclone program")
	}
	// The name may come with rclone's colon; the mount folder must not.
	if cloudName("icloud:") != "icloud" || cloudName("icloud") != "icloud" || mountDir(cloudName("icloud:")) != "/home/me/iCloud" {
		t.Fatal("cloudName")
	}
}

func TestLaunchdPlist(t *testing.T) {
	m := launchdPlist("io.cnc.mount.icloud", []string{"/Users/me/My & Apps/cnc", "mount", "icloud"}, 0, true, "/Users/me/Library/Logs/cnc.log")
	for _, want := range []string{
		"<string>io.cnc.mount.icloud</string>",
		"<string>/Users/me/My &amp; Apps/cnc</string>",
		"<key>RunAtLoad</key>", "<key>KeepAlive</key>", "<key>SuccessfulExit</key>",
		"<key>StandardErrorPath</key>", `<plist version="1.0">`,
	} {
		if !strings.Contains(m, want) {
			t.Fatalf("plist lacks %q:\n%s", want, m)
		}
	}
	if strings.Contains(m, "StartInterval") {
		t.Fatal("a mount is not a timer")
	}
	s := launchdPlist(syncLabel, []string{"/x/cnc", "sync"}, 300, false, "")
	if !strings.Contains(s, "<key>StartInterval</key>\n\t<integer>300</integer>") || strings.Contains(s, "KeepAlive") ||
		strings.Contains(s, "RunAtLoad") || strings.Contains(s, "StandardOutPath") {
		t.Fatalf("sync plist:\n%s", s)
	}
	if mountLabel("icloud") != "io.cnc.mount.icloud" {
		t.Fatal("label")
	}
}

func TestMacTerminalCommands(t *testing.T) {
	argv := []string{"sh", "-c", `cd '/Users/me/a "b"' && exec "$SHELL" -l`}
	none := func(string) bool { return false }
	only := func(app string) func(string) bool { return func(a string) bool { return a == app } }
	g := macTerminal(only("Ghostty"), argv)
	if strings.Join(g[:5], " ") != "open -na Ghostty --args -e" || g[len(g)-1] != argv[2] {
		t.Fatalf("ghostty: %q", g)
	}
	i := macTerminal(only("iTerm"), argv)
	if i[0] != "osascript" || !strings.Contains(strings.Join(i, " "), `tell application "iTerm"`) {
		t.Fatalf("iterm: %q", i)
	}
	tm := macTerminal(none, argv)
	script := strings.Join(tm, "\n")
	if tm[0] != "osascript" || !strings.Contains(script, `tell application "Terminal"`) ||
		!strings.Contains(script, `do script "'sh' '-c' 'cd '\\''/Users/me/a \"b\"'\\'' && exec \"$SHELL\" -l'"`) {
		t.Fatalf("terminal: %q", tm)
	}
}

func TestNativeICloudAndDefaults(t *testing.T) {
	home := t.TempDir()
	if nativeICloud(home) != "" {
		t.Fatal("no iCloud Drive folder yet")
	}
	if got := defaultRight("darwin", home, nil); got != (Location{"", home}) {
		t.Fatalf("no iCloud: %+v", got)
	}
	icloud := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	os.MkdirAll(icloud, 0o755)
	if nativeICloud(home) != icloud {
		t.Fatal("iCloud Drive folder found")
	}
	if got := defaultRight("darwin", home, []string{"s3"}); got != (Location{"", icloud}) {
		t.Fatalf("mac default: %+v", got)
	}
	if got := defaultRight("darwin", home, []string{"s3", "icloud"}); got != (Location{"icloud", ""}) {
		t.Fatalf("an icloud remote wins: %+v", got)
	}
	if got := defaultRight("linux", home, nil); got != (Location{"", home}) {
		t.Fatalf("linux ignores the folder: %+v", got)
	}
	if l := driveList(home, []string{"s3"}); strings.Join(l, ",") != "local,"+macICloud+",s3,+" {
		t.Fatalf("drives: %v", l)
	}
	if l := driveList(t.TempDir(), []string{"s3"}); strings.Join(l, ",") != "local,s3,+" {
		t.Fatalf("drives without: %v", l)
	}
}

func TestOpenCommandsPerSystem(t *testing.T) {
	if argv := openCommand("/x/a.zip"); len(argv) != 2 || argv[1] != "/x/a.zip" {
		t.Fatalf("open: %v", argv)
	}
	if mountOptions().CacheMaxSize != 20<<30 {
		t.Fatal("mount cache size")
	}
}

// Every rc method cnc uses is built into the binary.
func TestRCMethodsAreRegistered(t *testing.T) {
	rc, _ := fakeCloud(t)
	var list struct {
		Commands []struct{ Path string }
	}
	if err := rc.Call("rc/list", nil, &list); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, c := range list.Commands {
		have[c.Path] = true
	}
	for _, m := range []string{
		"operations/list", "operations/mkdir", "operations/copyfile", "operations/movefile", "operations/deletefile",
		"operations/purge", "operations/check", "sync/copy", "sync/move", "sync/bisync", "job/status", "job/stop",
		"core/stats", "core/obscure", "config/create", "config/update", "config/delete", "config/dump", "config/get",
		"config/listremotes", "config/providers", "rc/noop", "mount/mount",
	} {
		if !have[m] {
			t.Errorf("rc method %s is not built in", m)
		}
	}
	var providers struct{ Providers []struct{ Name string } }
	if err := rc.Call("config/providers", nil, &providers); err != nil || len(providers.Providers) < 40 {
		t.Fatalf("backends: %d %v", len(providers.Providers), err)
	}
}
