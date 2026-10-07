package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Two-way sync: a local folder and a cloud folder kept the same with
// rclone bisync. Changes on either side reach the other; the systemd
// timer installed by `cnc setup` runs `cnc sync` every five minutes.

type SyncPair struct {
	// Each side is a local path or "remote:path": any two places, so a
	// folder can be kept the same between this computer and iCloud, two
	// iCloud accounts, S3 and Google Drive, ...
	Path1   string    `json:"path1"`
	Path2   string    `json:"path2"`
	Mode    string    `json:"mode,omitempty"` // "" two-way; "link": Path1 moved into Path2 and is a link now; "keeping": that move is under way
	Ready   bool      `json:"ready"`          // the first full comparison (resync) is done
	LastRun time.Time `json:"lastRun"`
	LastErr string    `json:"lastError,omitempty"`

	OldLocal  string `json:"local,omitempty"` // written by the first version
	OldRemote string `json:"remote,omitempty"`
}

func configDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(d, "cnc")
}

func syncFile() string { return filepath.Join(configDir(), "sync.json") }

func LoadPairs() []SyncPair {
	var ps []SyncPair
	if data, err := os.ReadFile(syncFile()); err == nil {
		json.Unmarshal(data, &ps)
	}
	for i := range ps {
		if ps[i].Path1 == "" && ps[i].OldLocal != "" {
			ps[i].Path1, ps[i].Path2 = ps[i].OldLocal, ps[i].OldRemote
			ps[i].OldLocal, ps[i].OldRemote = "", ""
		}
	}
	return ps
}

// UpdatePairs changes sync.json under a lock, so cnc's window and the
// five-minute timer never overwrite each other's changes.
func UpdatePairs(change func([]SyncPair) []SyncPair) error {
	os.MkdirAll(configDir(), 0o700)
	lock, err := os.OpenFile(filepath.Join(configDir(), "sync.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return SavePairs(change(LoadPairs()))
}

func SavePairs(ps []SyncPair) error {
	os.MkdirAll(configDir(), 0o700)
	data, _ := json.MarshalIndent(ps, "", "  ")
	tmp := syncFile() + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, syncFile())
}

// Spec is how rclone names a location: a path, or "remote:path".
func (l Location) Spec() string {
	if l.Local() {
		return l.Path
	}
	return l.Remote + ":" + l.remote()
}

// FindPair returns the index of the two-way pair joining a and b (in
// either order), or -1. With b empty it finds any two-way pair that a is
// part of. Folders kept in the cloud (Mode "link") are not two-way pairs:
// they are shown as ↗ and found with FindLink.
func FindPair(ps []SyncPair, a, b Location) int {
	for i, p := range ps {
		if p.Mode != "" {
			continue
		}
		if b == (Location{}) {
			if p.Path1 == a.Spec() || p.Path2 == a.Spec() {
				return i
			}
			continue
		}
		if (p.Path1 == a.Spec() && p.Path2 == b.Spec()) || (p.Path1 == b.Spec() && p.Path2 == a.Spec()) {
			return i
		}
	}
	return -1
}

// FindLink returns the index of the record of a local folder kept in the
// cloud, or -1.
func FindLink(ps []SyncPair, local string) int { return findMode(ps, "link", local) }

// findMode finds the record of a local folder with this mode.
func findMode(ps []SyncPair, mode, local string) int {
	for i, p := range ps {
		if p.Mode == mode && p.Path1 == local {
			return i
		}
	}
	return -1
}

// TwoWayAround returns a two-way synced local folder that holds l or lies
// inside it, or "".
func TwoWayAround(ps []SyncPair, l Location) string {
	for _, p := range ps {
		if p.Mode != "" {
			continue
		}
		for _, side := range []string{p.Path1, p.Path2} {
			s := parseSpec(side)
			if l.Inside(s) || s.Inside(l) {
				return s.String()
			}
		}
	}
	return ""
}

// ToggleSync starts or stops keeping a and b the same; it reports which,
// and the pair when it was started.
func ToggleSync(a, b Location) (on bool, pair SyncPair, err error) {
	err = UpdatePairs(func(ps []SyncPair) []SyncPair {
		if i := FindPair(ps, a, b); i >= 0 {
			on = false
			return append(ps[:i], ps[i+1:]...)
		}
		on, pair = true, SyncPair{Path1: a.Spec(), Path2: b.Spec()}
		return append(ps, pair)
	})
	return on, pair, err
}

// MarkSynced records the result of a sync run done elsewhere (in cnc's
// window, through rclone's daemon). A pair stopped meanwhile stays stopped.
func MarkSynced(path1, path2 string, err error) {
	UpdatePairs(func(ps []SyncPair) []SyncPair {
		for i := range ps {
			if ps[i].Mode == "" && ps[i].Path1 == path1 && ps[i].Path2 == path2 {
				ps[i].LastRun = time.Now()
				if err != nil {
					ps[i].LastErr = err.Error()
				} else {
					ps[i].Ready, ps[i].LastErr = true, ""
				}
			}
		}
		return ps
	})
}

// bisyncParams are the settings every sync run uses.
func bisyncParams(p SyncPair) map[string]any {
	return map[string]any{
		"path1": p.Path1, "path2": p.Path2, "resync": !p.Ready,
		"createEmptySrcDirs": true, "resilient": true, "recover": true, "maxLock": "2m",
		"conflictResolve": "newer", "conflictLoser": "num",
	}
}

// StartSync runs one pair as a job of rclone's daemon, so cnc can show
// its progress and cancel it.
func StartSync(rc *RC, p SyncPair) (int64, error) { return rc.Async("sync/bisync", bisyncParams(p)) }

// RunSync syncs every pair once. The first run of a pair does a full
// comparison (--resync) that copies everything missing to both sides.
// Each result is written as soon as that pair is done, and only into a
// pair that still exists, so pairs started or stopped in cnc meanwhile
// stay as they were set.
func RunSync(log func(string)) error {
	var firstErr error
	for _, p := range LoadPairs() {
		if p.Mode != "" {
			continue // nothing to sync: the folder is the cloud folder
		}
		if i := FindPair(LoadPairs(), parseSpec(p.Path1), parseSpec(p.Path2)); i < 0 {
			continue // stopped while an earlier pair was syncing
		}
		args := []string{"bisync", p.Path1, p.Path2, "--create-empty-src-dirs", "--resilient", "--recover",
			"--max-lock", "2m", "--conflict-resolve", "newer", "--conflict-loser", "num"}
		if !p.Ready {
			args = append(args, "--resync")
		}
		log(fmt.Sprintf("syncing %s ⇄ %s", p.Path1, p.Path2))
		out, err := exec.Command("rclone", args...).CombinedOutput()
		var runErr error
		if err != nil {
			runErr = fmt.Errorf("%s", lastLine(string(out)))
			log("  error: " + runErr.Error())
			if firstErr == nil {
				firstErr = err
			}
		} else {
			log("  done")
		}
		MarkSynced(p.Path1, p.Path2, runErr)
	}
	return firstErr
}

// parseSpec reads what Spec wrote: a local path or "remote:path".
func parseSpec(s string) Location {
	if filepath.IsAbs(s) {
		return Location{"", s}
	}
	if r, p, ok := strings.Cut(s, ":"); ok {
		return Location{r, p}
	}
	return Location{"", s}
}

func lastLine(s string) string {
	lines := []rune(s)
	end := len(lines)
	for end > 0 && (lines[end-1] == '\n' || lines[end-1] == ' ') {
		end--
	}
	start := end
	for start > 0 && lines[start-1] != '\n' {
		start--
	}
	return string(lines[start:end])
}
