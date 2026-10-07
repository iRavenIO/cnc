package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	Mode    string    `json:"mode,omitempty"` // "" two-way; "link": Path1 moved into Path2 and is a link now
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

// FindPair returns the index of the pair joining a and b (in either
// order), or -1. With b empty it finds any pair that a is part of.
func FindPair(ps []SyncPair, a, b Location) int {
	for i, p := range ps {
		if b == (Location{}) {
			if p.Mode != "link" && (p.Path1 == a.Spec() || p.Path2 == a.Spec()) {
				return i // two-way pairs only: a link is shown as ↗ instead
			}
			continue
		}
		if (p.Path1 == a.Spec() && p.Path2 == b.Spec()) || (p.Path1 == b.Spec() && p.Path2 == a.Spec()) {
			return i
		}
	}
	return -1
}

// ToggleSync starts or stops keeping a and b the same; it reports which.
func ToggleSync(a, b Location) (bool, error) {
	ps := LoadPairs()
	if i := FindPair(ps, a, b); i >= 0 {
		ps = append(ps[:i], ps[i+1:]...)
		return false, SavePairs(ps)
	}
	ps = append(ps, SyncPair{Path1: a.Spec(), Path2: b.Spec()})
	return true, SavePairs(ps)
}

// MarkSynced records the result of a sync run done elsewhere (in cnc's
// window, through rclone's daemon).
func MarkSynced(path1, path2 string, err error) {
	ps := LoadPairs()
	for i := range ps {
		if ps[i].Path1 == path1 && ps[i].Path2 == path2 {
			ps[i].LastRun = time.Now()
			if err != nil {
				ps[i].LastErr = err.Error()
			} else {
				ps[i].Ready, ps[i].LastErr = true, ""
			}
		}
	}
	SavePairs(ps)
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
func RunSync(log func(string)) error {
	ps := LoadPairs()
	var firstErr error
	for i := range ps {
		p := &ps[i]
		if p.Mode == "link" {
			continue // nothing to sync: the folder is the cloud folder
		}
		args := []string{"bisync", p.Path1, p.Path2, "--create-empty-src-dirs", "--resilient", "--recover",
			"--max-lock", "2m", "--conflict-resolve", "newer", "--conflict-loser", "num"}
		if !p.Ready {
			args = append(args, "--resync")
		}
		log(fmt.Sprintf("syncing %s ⇄ %s", p.Path1, p.Path2))
		out, err := exec.Command("rclone", args...).CombinedOutput()
		p.LastRun = time.Now()
		if err != nil {
			p.LastErr = lastLine(string(out))
			log("  error: " + p.LastErr)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		p.Ready, p.LastErr = true, ""
		log("  done")
	}
	if err := SavePairs(ps); err != nil {
		return err
	}
	return firstErr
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
