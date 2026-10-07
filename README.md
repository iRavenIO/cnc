# cnc

Two panes for your disk and your clouds, like Norton Commander, with Vim
keys. It sits on top of [rclone](https://rclone.org), so iCloud Drive
works today and S3, Google Drive, Dropbox, OneDrive and the rest of
rclone's backends work the same way once linked.

- Copy, move, rename, delete and make folders between this computer and a
  cloud, or between two clouds, with progress.
- The cloud as a drive: `cnc setup` mounts iCloud at `~/iCloud`; files are
  listed at once and downloaded the moment something opens them.
- Sync any two places (this computer, iCloud, a second iCloud, S3, Google
  Drive ...): open them in the two panes and press F9.
  - 1, two-way: both keep everything and stay the same, every five minutes
    (rclone bisync).
  - 2, keep it in the right pane: the left folder is copied to the right
    (cloud) folder, checked, deleted here, and replaced by a link. It still
    lists everything and opens like before; files download when opened.
    `p` downloads files to keep them here, `u` frees the space again.
- Copies, moves, deletes and syncs show a progress window: Esc cancels,
  `b` or `F11` sends it to the background, `F11` or `w` brings it back.
- Colours follow the current Omarchy theme.

## Requirements

- rclone 1.69 or newer (iCloud Drive backend), FUSE (`fusermount3`)
- For iCloud: Advanced Data Protection off, and "Access iCloud Data on the
  Web" on. Apple asks to sign in again every 30 days.

## Use

```
go build -o cnc . && install -m755 cnc ~/.local/bin/cnc

cnc login          # pick a cloud: iCloud, Google Drive, S3, Dropbox, OneDrive, SFTP, any rclone service
cnc login icloud   # or name it: Apple ID, password, 2FA code
cnc setup          # mount it (iCloud at ~/iCloud) and start the sync timer
cnc                # left: this folder, right: iCloud
cnc ~/Sites icloud:Documents
cnc status         # linked clouds and synced folders
```

Passwords and keys go straight to rclone over a private socket; cnc keeps
no copy of them. In the commander, `F10` then "link a cloud" does the same.

## Keys

| Keys | |
|---|---|
| `j` `k` `h` `l`, arrows, `gg` `G`, `Ctrl+d/u` | move, open, go up |
| `Tab` | other pane |
| `Space` / `Insert`, `*`, `Esc` | mark, invert, unmark |
| `F5` `c` `yy` | copy to the other pane |
| `F6` `m` | move to the other pane |
| `F2` `r` | rename |
| `F7` `n` | new folder |
| `F8` `dd` `Del` | delete (asks first) |
| `Enter` / `o` | open: videos and music in mpv, photos in imv (←/→ for the rest of the folder), other files in their app; cloud files are downloaded first |
| `X` | close the app opened from cnc |
| `F3` `v` / `F4` `e` | view / edit text |
| `F9` `s` | sync the two panes: 1 two-way, 2 keep it in the right pane |
| `p` / `u` | download here / free the space (cloud files) |
| `F11` `w` | background jobs: progress window, press again to hide |
| `/` | filter the folder as you type |
| `T` | terminal in this folder (SSH session on an SFTP server) |
| `F10`, `Alt+1`, `Alt+2` | choose a disk or cloud for a pane, or link a new one |
| `:cd`, `:mkdir`, `:sync`, `:drive`, `:q` | commands |
| `F12` `q` | quit |
| `?` / `F1` | help |

In a cloud pane, ☁ means the file is only in the cloud and ✓ that it is
also on this computer.
