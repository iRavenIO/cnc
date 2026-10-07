package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// "Keep it in the cloud": a local folder moves into a cloud folder and
// leaves a link behind. The link points into cnc's mount of that cloud,
// so the folder still lists everything and opens like before, but files
// take no space here until they are opened or pinned (p), and can be
// freed again (u).

// cloudOf tells whether a local path lies inside the mount of a linked
// cloud (directly or through a link) and where that is in the cloud.
func cloudOf(path string, remotes []string) (Location, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	for _, r := range remotes {
		root := mountDir(r)
		if real == root || strings.HasPrefix(real, root+string(os.PathSeparator)) {
			rel := strings.TrimPrefix(strings.TrimPrefix(real, root), string(os.PathSeparator))
			return Location{r, filepath.ToSlash(rel)}, true
		}
	}
	return Location{}, false
}

// cachedIn reports which names in a cloud folder are already downloaded.
func cachedIn(cloud Location, names []string) map[string]bool {
	out := map[string]bool{}
	dir := vfsCacheDir(cloud)
	for _, n := range names {
		if st, err := os.Stat(filepath.Join(dir, n)); err == nil && !st.IsDir() && st.Size() > 0 {
			out[n] = true
		}
	}
	return out
}

// keepProblems lists what in a folder cannot be kept in the cloud safely:
// links (rclone does not copy them, so they would be lost) and other disks
// mounted inside it (they would be uploaded, and are not ours to delete).
func keepProblems(dir string) []string {
	root, err := os.Stat(dir)
	if err != nil {
		return []string{err.Error()}
	}
	dev := root.Sys().(*syscall.Stat_t).Dev
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if len(out) >= 5 {
			return filepath.SkipAll
		}
		if err != nil {
			out = append(out, p+": "+err.Error())
			return nil
		}
		switch {
		case d.Type()&os.ModeSymlink != 0:
			out = append(out, p+" is a link")
		case d.IsDir() && p != dir:
			if st, err := os.Stat(p); err == nil && st.Sys().(*syscall.Stat_t).Dev != dev {
				out = append(out, p+" is another disk")
				return filepath.SkipDir
			}
		case !d.IsDir() && !d.Type().IsRegular():
			out = append(out, p+" is not a regular file")
		}
		return nil
	})
	return out
}

// sameFiles checks that every file under local is in the cloud folder,
// seen through the mount, with the same size.
func sameFiles(local, mount string) error {
	return filepath.WalkDir(local, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(local, p)
		if d.Type()&os.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
			return fmt.Errorf("%s is not a regular file", rel)
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st, err := os.Stat(filepath.Join(mount, rel))
		if err != nil || st.Size() != info.Size() {
			return fmt.Errorf("%s is not in the cloud yet", rel)
		}
		return nil
	})
}

// swapToLink replaces the local folder by a link to its copy in the
// cloud mount, then deletes the old local files. It only runs after the
// copy has been checked, and checks again after the folder is moved
// aside, so nothing written in between is lost.
func swapToLink(local Location, cloud Location) error {
	if !mounted(cloud.Remote) {
		return fmt.Errorf("%s is not mounted: run cnc setup %s", cloud.Remote, cloud.Remote)
	}
	target := cloud.MountPath()
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return fmt.Errorf("the copy is not visible at %s yet; try again in a minute", target)
	}
	old := fmt.Sprintf("%s.cnc-moving-%d", local.Path, time.Now().Unix())
	if err := os.Rename(local.Path, old); err != nil {
		return err
	}
	if err := sameFiles(old, target); err != nil {
		os.Rename(old, local.Path) // put it back as it was
		return fmt.Errorf("nothing was deleted here: %v; try F9 again", err)
	}
	if err := os.Symlink(target, local.Path); err != nil {
		os.Rename(old, local.Path)
		return err
	}
	return os.RemoveAll(old)
}

// ---------- jobs that cnc runs itself (pinning reads files through the mount) ----------

type localJob struct {
	mu      sync.Mutex
	bytes   int64
	total   int64
	files   int
	nfiles  int
	current string
	done    bool
	err     error
	cancel  context.CancelFunc
}

func (j *localJob) snapshot() (Stats, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := Stats{Bytes: j.bytes, TotalBytes: j.total, Transfers: int64(j.files), Total: int64(j.nfiles)}
	if j.current != "" && !j.done {
		pct := 0
		if j.total > 0 {
			pct = int(j.bytes * 100 / j.total)
		}
		st.Transferring = []Running{{Name: j.current, Percentage: pct}}
	}
	return st, j.done, j.err
}

// Pin downloads files (or whole folders) through the mount, so they stay
// on this computer.
// The folders are walked in the background too: through a cloud mount
// that takes a while.
func Pin(paths []string) *localJob {
	ctx, cancel := context.WithCancel(context.Background())
	j := &localJob{cancel: cancel}
	go func() {
		var files []string
		for _, p := range paths {
			filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return filepath.SkipAll
				}
				if err == nil && d.Type().IsRegular() {
					if info, err := d.Info(); err == nil {
						files = append(files, f)
						j.mu.Lock()
						j.total += info.Size()
						j.nfiles++
						j.mu.Unlock()
					}
				}
				return nil
			})
		}
		buf := make([]byte, 1<<20)
		var err error
		for _, f := range files {
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
			j.mu.Lock()
			j.current = filepath.Base(f)
			j.mu.Unlock()
			if e := readAll(ctx, f, buf, j); e != nil {
				err = e
				break
			}
			j.mu.Lock()
			j.files++
			j.mu.Unlock()
		}
		j.mu.Lock()
		j.done, j.err, j.current = true, err, ""
		j.mu.Unlock()
	}()
	return j
}

func readAll(ctx context.Context, path string, buf []byte, j *localJob) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := f.Read(buf)
		j.mu.Lock()
		j.bytes += int64(n)
		j.mu.Unlock()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Unpin frees downloaded copies. rclone cannot drop single files from its
// cache while it runs, so the mount is stopped for a moment (it refuses if
// a file is open), the cached copies are removed, and it starts again.
func Unpin(remote string, items []Location) error {
	unit := "cnc-mount-" + remote + ".service"
	if out, err := exec.Command("systemctl", "--user", "stop", unit).CombinedOutput(); err != nil {
		return fmt.Errorf("could not pause the %s mount: %s", remote, strings.TrimSpace(string(out)))
	}
	defer exec.Command("systemctl", "--user", "start", unit).Run()
	if mounted(remote) {
		return fmt.Errorf("a file in %s is still open; close it and try again", mountDir(remote))
	}
	// The mount is stopped now, so the cache is settled. A file changed
	// here and not uploaded yet exists only in the cache: never free it.
	for _, it := range items {
		if f := dirtyIn(vfsMetaDir(it)); f != "" {
			return fmt.Errorf("%s has changes that are not in the cloud yet; free it once they are uploaded", f)
		}
	}
	for _, it := range items {
		if err := os.RemoveAll(vfsCacheDir(it)); err != nil {
			return err
		}
		if err := os.RemoveAll(vfsMetaDir(it)); err != nil {
			return err
		}
	}
	return nil
}

// dirtyIn returns the first file under a vfsMeta path (a file or a folder)
// that rclone still has to upload, or "".
func dirtyIn(meta string) string {
	found := ""
	filepath.WalkDir(meta, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var item struct {
			Dirty bool `json:"Dirty"`
		}
		if json.Unmarshal(data, &item) == nil && item.Dirty {
			found = filepath.Base(p)
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func vfsMetaDir(l Location) string {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		base = filepath.Join(os.Getenv("HOME"), ".cache")
	}
	return filepath.Join(base, "rclone", "vfsMeta", l.Remote, filepath.FromSlash(l.Path))
}
