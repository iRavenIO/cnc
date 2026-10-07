package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/rclone/rclone/cmd/mountlib"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/vfs/vfscommon"
)

// cnc mount <remote>: the cloud as a folder (~/iCloud), served by rclone
// inside this process until it is stopped. `cnc setup` runs it as a
// service. Files are listed at once and downloaded when something reads
// them; they stay in rclone's cache for up to 30 days, 20 GB in all.

// mountOptions are the cache settings of the mount.
func mountOptions() vfscommon.Options {
	o := vfscommon.Opt
	o.CacheMode = vfscommon.CacheModeFull
	o.CacheMaxAge = fs.Duration(720 * time.Hour)
	o.CacheMaxSize = 20 << 30
	o.DirCacheTime = fs.Duration(5 * time.Minute)
	o.PollInterval = fs.Duration(time.Minute)
	return o
}

// cloudName is a cloud's name as rclone lists it: "icloud", also when it
// is written "icloud:".
func cloudName(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ":") }

func Mount(remote string) error {
	remote = cloudName(remote)
	if _, err := StartRC(); err != nil {
		return err
	}
	_, fn := mountlib.ResolveMountMethod(mountType)
	if fn == nil {
		return fmt.Errorf("this build cannot mount (%s)", mountType)
	}
	dir := mountDir(remote)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := fs.NewFs(context.Background(), remote+":")
	if err != nil {
		return err
	}
	vo, mo := mountOptions(), mountlib.Opt
	mnt := mountlib.NewMountPoint(fn, dir, f, &mo, &vo)
	if _, err := mnt.Mount(); err != nil {
		return err
	}
	notifyReady()
	return mnt.Wait()
}
