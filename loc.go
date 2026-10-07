package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rclone/rclone/fs/config"
)

// A Location is a directory on this computer (Remote == "") or on a cloud
// remote configured in rclone ("icloud", later "s3", "gdrive" ...).
type Location struct {
	Remote string
	Path   string // absolute for local, relative to the remote root otherwise
}

func (l Location) Local() bool { return l.Remote == "" }

func (l Location) String() string {
	if l.Local() {
		if home := os.Getenv("HOME"); home != "" && strings.HasPrefix(l.Path, home) {
			return "~" + strings.TrimPrefix(l.Path, home)
		}
		return l.Path
	}
	return l.Remote + ":/" + l.Path
}

// fs and remote are how rclone names a path: the local disk is the "/"
// filesystem, a cloud is "name:".
func (l Location) fs() string {
	if l.Local() {
		return "/"
	}
	return l.Remote + ":"
}

func (l Location) remote() string { return strings.TrimPrefix(l.Path, "/") }

func (l Location) Join(name string) Location {
	if l.Local() {
		return Location{"", filepath.Join(l.Path, name)}
	}
	return Location{l.Remote, strings.TrimPrefix(path.Join(l.Path, name), "/")}
}

func (l Location) Parent() Location {
	if l.Local() {
		return Location{"", filepath.Dir(l.Path)}
	}
	p := path.Dir(l.Path)
	if p == "." || p == "/" {
		p = ""
	}
	return Location{l.Remote, p}
}

func (l Location) Base() string {
	if l.Local() {
		return filepath.Base(l.Path)
	}
	if l.Path == "" {
		return l.Remote + ":"
	}
	return path.Base(l.Path)
}

// MountPath is where a cloud location shows up on disk through cnc's
// mount (~/iCloud for the icloud remote), so programs can open its files;
// they download the moment they are read.
func (l Location) MountPath() string {
	if l.Local() {
		return l.Path
	}
	return filepath.Join(mountDir(l.Remote), filepath.FromSlash(l.Path))
}

func mountDir(remote string) string {
	name := remote
	if remote == "icloud" {
		name = "iCloud"
	}
	return filepath.Join(os.Getenv("HOME"), name)
}

// nativeICloud is the iCloud Drive folder a Mac already has, or "".
func nativeICloud(home string) string {
	p := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return ""
}

// defaultRight is the right pane at start: an iCloud remote, else on a
// Mac its own iCloud Drive, else the home folder.
func defaultRight(goos, home string, remotes []string) Location {
	for _, r := range remotes {
		if r == "icloud" {
			return Location{"icloud", ""}
		}
	}
	if goos == "darwin" {
		if p := nativeICloud(home); p != "" {
			return Location{"", p}
		}
	}
	return Location{"", home}
}

type Entry struct {
	Name    string
	Size    int64
	Dir     bool
	ModTime time.Time
	Cached  bool // cloud file already downloaded to this computer
	InCloud bool // local entry that lives in a cloud (inside a mount)
	Link    bool // local symlink (a folder kept in the cloud is one)
}

// List reads a directory, folders first, then by name.
func List(rc *RC, l Location) ([]Entry, error) {
	var out []Entry
	if l.Local() {
		des, err := os.ReadDir(l.Path)
		if err != nil {
			return nil, err
		}
		for _, d := range des {
			info, err := d.Info()
			if err != nil {
				continue
			}
			isDir, link := d.IsDir(), d.Type()&os.ModeSymlink != 0
			if link {
				if st, err := os.Stat(filepath.Join(l.Path, d.Name())); err == nil {
					isDir = st.IsDir()
				}
			}
			out = append(out, Entry{Name: d.Name(), Size: info.Size(), Dir: isDir, ModTime: info.ModTime(), Link: link})
		}
	} else {
		var res struct {
			List []struct {
				Name    string
				Size    int64
				IsDir   bool
				ModTime time.Time
			} `json:"list"`
		}
		if err := rc.Call("operations/list", map[string]any{"fs": l.fs(), "remote": l.remote()}, &res); err != nil {
			return nil, err
		}
		cache := vfsCacheDir(l)
		for _, e := range res.List {
			en := Entry{Name: e.Name, Size: e.Size, Dir: e.IsDir, ModTime: e.ModTime}
			if !e.IsDir {
				if st, err := os.Stat(filepath.Join(cache, e.Name)); err == nil && st.Size() > 0 {
					en.Cached = true
				}
			}
			out = append(out, en)
		}
	}
	if l.Local() {
		// A folder kept in the cloud: show which files are downloaded.
		if cloud, ok := cloudOf(l.Path, rc.Remotes()); ok {
			var names []string
			for _, e := range out {
				names = append(names, e.Name)
			}
			cached := cachedIn(cloud, names)
			for i := range out {
				out[i].Cached = cached[out[i].Name]
				out[i].InCloud = !out[i].Dir
			}
		}
	}
	sortEntries(out)
	return out, nil
}

func sortEntries(es []Entry) {
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].Dir != es[j].Dir {
			return es[i].Dir
		}
		return strings.ToLower(es[i].Name) < strings.ToLower(es[j].Name)
	})
}

// vfsCacheDir is where rclone's mount keeps downloaded copies of a cloud
// directory's files: in rclone's own cache folder (os.UserCacheDir/rclone,
// ~/Library/Caches/rclone on a Mac), which is asked rather than guessed.
func vfsCacheDir(l Location) string {
	return filepath.Join(config.GetCacheDir(), "vfs", l.Remote, filepath.FromSlash(l.Path))
}

// ---------- operations, all through rclone so local and cloud are alike ----------

// Copy copies a file or a whole folder from src into the directory dst.
func Copy(rc *RC, src Location, isDir bool, dst Location) (int64, error) {
	target := dst.Join(src.Base())
	if isDir {
		return rc.Async("sync/copy", map[string]any{
			"srcFs": src.fs() + src.remote(), "dstFs": target.fs() + target.remote(), "createEmptySrcDirs": true,
		})
	}
	return rc.Async("operations/copyfile", map[string]any{
		"srcFs": src.fs(), "srcRemote": src.remote(), "dstFs": target.fs(), "dstRemote": target.remote(),
	})
}

// Move moves a file or folder into the directory dst, or renames it when
// dst is the full new location (rename == true). replace: a file already
// there was confirmed to be replaced; it is replaced even when rclone would
// call the two the same (same size and time) and only delete the source.
func Move(rc *RC, src Location, isDir bool, dst Location, rename bool, replace ...bool) (int64, error) {
	target := dst
	if !rename {
		target = dst.Join(src.Base())
	}
	if isDir {
		return rc.Async("sync/move", map[string]any{
			"srcFs": src.fs() + src.remote(), "dstFs": target.fs() + target.remote(),
			"createEmptySrcDirs": true, "deleteEmptySrcDirs": true,
		})
	}
	in := map[string]any{
		"srcFs": src.fs(), "srcRemote": src.remote(), "dstFs": target.fs(), "dstRemote": target.remote(),
	}
	if len(replace) > 0 && replace[0] {
		in["_config"] = map[string]any{"IgnoreTimes": true}
	}
	return rc.Async("operations/movefile", in)
}

func Delete(rc *RC, l Location, isDir bool) (int64, error) {
	if isDir {
		return rc.Async("operations/purge", map[string]any{"fs": l.fs(), "remote": l.remote()})
	}
	return rc.Async("operations/deletefile", map[string]any{"fs": l.fs(), "remote": l.remote()})
}

func Mkdir(rc *RC, l Location) error {
	return rc.Call("operations/mkdir", map[string]any{"fs": l.fs(), "remote": l.remote()}, nil)
}

// Inside reports whether l is a or lies below it, on the same disk or
// cloud (copying a folder into itself would never end).
func (l Location) Inside(a Location) bool {
	if l.Remote != a.Remote {
		return false
	}
	if l.Local() {
		return l.Path == a.Path || strings.HasPrefix(l.Path, strings.TrimSuffix(a.Path, "/")+"/")
	}
	return a.Path == "" || l.Path == a.Path || strings.HasPrefix(l.Path, a.Path+"/")
}

// isLink tells whether a local path is a symlink itself (not what it
// points to).
func isLink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func humanSize(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func trimSlashes(s string) string { return strings.Trim(s, "/") }

func cleanPath(s string) string { return filepath.Clean(s) }
