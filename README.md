# cnc

Two panes for your disk and your clouds, like Norton Commander, with Vim
keys. It sits on top of [rclone](https://rclone.org), so iCloud Drive
works today and S3, Google Drive, Dropbox, OneDrive and the rest of
rclone's backends work the same way once linked.

- Copy, move, rename, delete and make folders between this computer and a
  cloud, or between two clouds, with progress.
- The cloud as a drive: `cnc setup` mounts iCloud at `~/iCloud`; files are
  listed at once and downloaded the moment something opens them.
- Two-way sync: put a local folder and a cloud folder side by side, press
  F9, and they are kept the same every five minutes (rclone bisync).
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
no copy of them. In the commander, `D` then "link a cloud" does the same.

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
| `F3` `v` / `F4` `e` / `o` | view, edit, open with its app |
| `F9` `s` | two-way sync of the two panes |
| `/` | filter the folder as you type |
| `D`, `Alt+1`, `Alt+2` | choose a disk or cloud for a pane |
| `:cd`, `:mkdir`, `:sync`, `:drive`, `:q` | commands |
| `?` / `F1` | help |

In a cloud pane, ☁ means the file is only in the cloud and ✓ that it is
also on this computer.
