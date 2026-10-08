# cnc

Two panes for your disk and your clouds, like Norton Commander, with Vim
keys. rclone is built in (one file, nothing else to install), so iCloud Drive
works today and S3, Google Drive, Dropbox, OneDrive and the rest of
rclone's backends work the same way once linked.

- Copy, move, rename, delete and make folders between this computer and a
  cloud, or between two clouds, with progress. A file or folder that is
  already there is only replaced after you say so. When both panes show
  the same files by different ways (a link, `~/iCloud/X` and `icloud:X`),
  copy, move and sync are refused. A folder that holds a mounted disk or
  cloud (such as `~/iCloud` itself) is never deleted or moved as a whole.
- The cloud as a drive: `cnc setup` mounts iCloud at `~/iCloud`; files are
  listed at once and downloaded the moment something opens them.
- Sync any two places (this computer, iCloud, a second iCloud, S3, Google
  Drive ...): open them in the two panes and press F9.
  - 1, two-way: both keep everything and stay the same, every five minutes
    (rclone bisync, built in).
  - 2, keep it in the right pane: the left folder is copied to the right
    (cloud) folder, checked, deleted here, and replaced by a link. It still
    lists everything and opens like before; files download when opened.
    `p` downloads files to keep them here, `u` frees the space again.
    An empty cloud folder takes the files itself; otherwise they go into a
    new folder of the same name inside it. A folder holding links or
    another disk is refused, since those cannot be uploaded, and so is a
    folder inside (or around) a two-way synced one. If it stops half way,
    F9 2 on the same folder goes on into the same cloud folder.
  - F9 on two panes that are already synced offers to stop it.
  - Deleting the link (F8) removes only the link: the folder stays in the
    cloud. Deleting files inside it deletes them in the cloud, and cnc says
    so.
- Copies, moves, deletes and syncs show a progress window: Esc cancels,
  `b` or `F11` sends it to the background, `F11` or `w` brings it back.
  Quitting (`F12`, `q`, `:q`, `Ctrl+C`) while something runs asks first;
  `:q!` or a second `Ctrl+C` quits anyway.
- Cloud files are downloaded to `~/.cache/cnc/open` to be opened (copies
  unused for a day are removed). `F4` on a cloud file saves back to the
  cloud: through the mount when there is one, otherwise the changed copy
  is uploaded when the editor closes. Copies opened in other apps are
  read-only, so an app cannot quietly save into the copy.
- `p` keeps files in the mount's cache, which holds up to 20 GB for up to
  30 days; rclone may drop older ones after that (they download again when
  opened). `u` refuses files whose changes are not uploaded yet.
- Colours follow the current Omarchy theme when there is one, and a
  built-in dark theme otherwise (a Mac).

## Install

| System | Command |
|---|---|
| macOS, or Linux with Homebrew | `brew tap koushamad/tap https://gitlab.com/koushamad/homebrew-tap` then `brew install cnc` |
| Arch, Omarchy, Manjaro | `yay -S cnc-bin` |
| Debian, Ubuntu, Mint | add the apt repository, then `sudo apt install cnc` |
| Fedora, RHEL, openSUSE | add the rpm repository, then `sudo dnf install cnc` (or `zypper`) |
| Alpine | add the apk repository, then `apk add cnc` |
| Any Mac or Linux | `curl -fsSL https://koushamad.gitlab.io/packages/install.sh \| sh -s cnc` |
| Go 1.27+ | `go install gitlab.com/koushamad/cnc@latest` |

Adding the apt, rpm or apk repository is one copy and paste each, on
https://koushamad.gitlab.io/packages. Every release is also on the
[releases page](https://gitlab.com/koushamad/cnc/-/releases) as plain
archives for macOS and Linux (amd64 and arm64) with checksums.

cnc is one file per system with rclone inside it. From source: `make build`
(Go 1.27, no cgo, no other tools); `make dist` builds all four.

- For iCloud: Advanced Data Protection off, and "Access iCloud Data on the
  Web" on. Apple asks to sign in again every 30 days.
- Linux: `fusermount3` (package `fuse3`) and FUSE in the kernel are needed
  for `cnc setup` (the mount) and nothing else. It is the one thing cnc
  does not carry. Browsing, copying and syncing work without it.
- Mac: nothing to install. The mount uses rclone's `nfsmount`: cnc serves
  the cloud as NFS on localhost and mounts it with macOS's own NFS client,
  so macFUSE is not needed. `cnc setup` asks macOS to run a LaunchAgent
  (`~/Library/LaunchAgents/io.cnc.mount.<cloud>.plist`) for the mount and
  another (`io.cnc.sync`, every 300 seconds) for the sync timer; logs are
  in `~/Library/Logs/cnc-*.log`. A cnc downloaded from a browser may need
  `xattr -d com.apple.quarantine cnc` once.
- On a Mac, iCloud Drive is already there: F10 lists it as "iCloud Drive
  (this Mac)" (`~/Library/Mobile Documents/com~apple~CloudDocs`), and it is
  the right pane at start when no `icloud` cloud is linked. Link `icloud`
  with `cnc login` only to reach a second Apple ID, or to sync it like any
  other cloud.
- On Linux the mount is a systemd user service
  (`~/.config/systemd/user/cnc-mount-<cloud>.service`) running `cnc mount`,
  and the sync timer is `cnc-sync.timer`.
- Opening files: `open` on a Mac (photos in Preview, music and video in
  mpv when it is installed, else the default app), `xdg-open` on Linux
  (mpv and imv when installed). `T` opens Ghostty, iTerm or Terminal on a
  Mac.
- rclone's own cache lives in rclone's usual place (`~/.cache/rclone` on
  Linux, `~/Library/Caches/rclone` on a Mac); its log for the commander is
  `cnc/rclone.log` next to it. Your `rclone.conf` (or `RCLONE_CONFIG`) is
  used as it is, so clouds linked with a separate rclone work too.

## Use

```
cnc login          # pick a cloud: iCloud, Google Drive, S3, Dropbox, OneDrive, SFTP, any rclone service
cnc login icloud   # or name it: Apple ID, password, 2FA code
cnc setup          # mount it (iCloud at ~/iCloud) and start the sync timer
cnc                # left: this folder, right: iCloud
cnc ~/Sites icloud:Documents
cnc status         # linked clouds and synced folders
```

Passwords and keys go straight to rclone inside cnc; cnc keeps no copy of
them.

## Keys

| Keys | |
|---|---|
| `j` `k` `h` `l`, arrows, `gg` `G`, `Home` `End`, `Ctrl+d/u` | move, open, go up |
| `Tab` | other pane |
| `=` | the same folder in the other pane |
| `Ctrl+r` | refresh |
| `Space` / `Insert`, `*`, `Esc` | mark, invert, unmark |
| `F5` `c` `yy` | copy to the other pane |
| `F6` `m` | move to the other pane |
| `F2` `r` `Shift+F6` | rename |
| `F7` `n` | new folder |
| `F8` `dd` `Del` | delete (asks first; `y` or `Enter` confirms, `n` or `Esc` does not) |
| `Enter` / `o` | open: videos and music in mpv, photos in imv (←/→ for the rest of the folder; Preview on a Mac), other files in their app; cloud files are downloaded first |
| `X` | close the app opened from cnc |
| `F3` `v` / `F4` `e` | view / edit text |
| `F9` `s` | sync the two panes: 1 two-way, 2 keep it in the right pane |
| `p` / `u` | download here / free the space (cloud files) |
| `F11` `w` | background jobs: progress window, press again to hide |
| `/` | filter the folder as you type |
| `T` | terminal in this folder (SSH session on an SFTP server) |
| `F10` `D`, `Alt+1`, `Alt+2` | choose a disk or cloud for a pane, or link a new one |
| `:cd`, `:mkdir`, `:sync`, `:drive` (`:d`), `:login`, `:q` (`:q!` without asking) | commands |
| `F12` `q` | quit (asks while jobs run) |
| `?` / `F1` | help |

In a cloud pane, ☁ means the file is only in the cloud and ✓ that it is
also on this computer.

## License

MIT, see [LICENSE](LICENSE).

cnc builds in [rclone](https://github.com/rclone/rclone), Copyright (C) 2012
by Nick Craig-Wood, also under the MIT license. The other Go modules keep
their own licenses.
