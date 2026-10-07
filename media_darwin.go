package main

import (
	"io/fs"
	"syscall"
	"time"
)

func accessTime(info fs.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Atimespec.Unix()), true
}

// openCommand opens a file in the app macOS picks for it.
func openCommand(path string) []string { return []string{"open", path} }

// imageCommand shows a photo in Preview, together with the other photos
// of the folder (the one asked for first), which Preview lets you page
// through in one window.
func imageCommand(path string, siblings []string) []string {
	argv := []string{"open", "-a", "Preview", path}
	for _, s := range siblings {
		if s != path {
			argv = append(argv, s)
		}
	}
	return argv
}
