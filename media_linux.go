package main

import (
	"io/fs"
	"os/exec"
	"syscall"
	"time"
)

// accessTime is when a file was last read.
func accessTime(info fs.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Atim.Unix()), true
}

// openCommand opens a file in the app the desktop picks for it.
func openCommand(path string) []string { return []string{"xdg-open", path} }

// imageCommand shows a photo in imv, with the other photos of the folder
// to go through; nil when imv is not installed.
func imageCommand(path string, siblings []string) []string {
	if _, err := exec.LookPath("imv"); err != nil {
		return nil
	}
	return append([]string{"imv", "-n", path, "--"}, siblings...)
}
