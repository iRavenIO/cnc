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
	Local   string    `json:"local"`
	Remote  string    `json:"remote"` // "icloud:Documents/Work"
	Ready   bool      `json:"ready"`  // the first full comparison (resync) is done
	LastRun time.Time `json:"lastRun"`
	LastErr string    `json:"lastError,omitempty"`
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

func remoteSpec(l Location) string { return l.Remote + ":" + l.remote() }

// FindPair returns the index of the pair for a local folder or cloud
// folder, -1 when there is none.
func FindPair(ps []SyncPair, l Location) int {
	for i, p := range ps {
		if (l.Local() && p.Local == l.Path) || (!l.Local() && p.Remote == remoteSpec(l)) {
			return i
		}
	}
	return -1
}

// ToggleSync starts or stops syncing local with cloud and reports which.
func ToggleSync(local, cloud Location) (bool, error) {
	ps := LoadPairs()
	if i := FindPair(ps, local); i >= 0 {
		ps = append(ps[:i], ps[i+1:]...)
		return false, SavePairs(ps)
	}
	ps = append(ps, SyncPair{Local: local.Path, Remote: remoteSpec(cloud)})
	return true, SavePairs(ps)
}

// RunSync syncs every pair once. The first run of a pair does a full
// comparison (--resync) that copies everything missing to both sides.
func RunSync(log func(string)) error {
	ps := LoadPairs()
	var firstErr error
	for i := range ps {
		p := &ps[i]
		args := []string{"bisync", p.Local, p.Remote, "--create-empty-src-dirs", "--resilient", "--recover",
			"--max-lock", "2m", "--conflict-resolve", "newer", "--conflict-loser", "num"}
		if !p.Ready {
			args = append(args, "--resync")
		}
		log(fmt.Sprintf("syncing %s ⇄ %s", p.Local, p.Remote))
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
