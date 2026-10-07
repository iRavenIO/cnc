package main

import _ "github.com/rclone/rclone/cmd/nfsmount"

// mountType is how rclone mounts here: it serves the cloud as NFS on
// localhost and mounts that with macOS's built-in NFS client, so no
// macFUSE is needed.
const mountType = "nfsmount"

func notifyReady() {}
