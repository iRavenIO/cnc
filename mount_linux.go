package main

import (
	"net"
	"os"

	_ "github.com/rclone/rclone/cmd/mount2"
)

// mountType is how rclone mounts here: FUSE in pure Go (go-fuse). It
// needs the system's fusermount3 and FUSE in the kernel.
const mountType = "mount2"

// notifyReady tells systemd the mount is up (the unit is Type=notify).
func notifyReady() {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return
	}
	if addr[0] == '@' {
		addr = "\x00" + addr[1:]
	}
	conn, err := net.Dial("unixgram", addr)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.Write([]byte("READY=1"))
}
