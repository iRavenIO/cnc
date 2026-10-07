package main

import (
	"strings"

	"golang.org/x/sys/unix"
)

func mountTable() []mountEntry {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n <= 0 {
		return nil
	}
	buf := make([]unix.Statfs_t, n)
	n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT)
	if err != nil {
		return nil
	}
	out := make([]mountEntry, 0, n)
	for _, st := range buf[:n] {
		out = append(out, mountEntry{
			Dev:    cString(st.Mntfromname[:]),
			Point:  cString(st.Mntonname[:]),
			FSType: cString(st.Fstypename[:]),
		})
	}
	return out
}

func cString(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}
