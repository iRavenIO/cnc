package main

import (
	"path/filepath"
	"strings"
)

// The table of mounted disks, read the way each system offers it
// (mounts_linux.go, mounts_darwin.go).

type mountEntry struct {
	Dev, Point, FSType string
}

// parseProcMounts reads /proc/self/mounts, which writes spaces, tabs and
// backslashes in names as octal escapes.
func parseProcMounts(data string) []mountEntry {
	unesc := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var out []mountEntry
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		out = append(out, mountEntry{Dev: unesc.Replace(f[0]), Point: unesc.Replace(f[1]), FSType: f[2]})
	}
	return out
}

// ours tells whether a mount is one of cnc's clouds: rclone's FUSE mount
// on Linux, rclone's local NFS server on macOS.
func (e mountEntry) ours() bool {
	return e.FSType == "fuse.rclone" || (e.FSType == "nfs" && strings.HasPrefix(e.Dev, "localhost:"))
}

func mountedIn(table []mountEntry, dir string) bool {
	for _, e := range table {
		if e.Point == dir && e.ours() {
			return true
		}
	}
	return false
}

// mounted tells whether a cloud's mount folder has cnc's mount on it.
func mounted(remote string) bool { return mountedIn(mountTable(), mountDir(remote)) }

// holdsMountIn names a disk or cloud mounted at real or inside it.
func holdsMountIn(table []mountEntry, real string) string {
	for _, e := range table {
		if e.Point == real || strings.HasPrefix(e.Point, strings.TrimSuffix(real, "/")+"/") {
			return e.Point
		}
	}
	return ""
}

// holdsMount names a disk or cloud mounted at a local path or inside it:
// deleting or moving that folder would go into the mount and empty it.
func holdsMount(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	return holdsMountIn(mountTable(), real)
}
