package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	_ "github.com/rclone/rclone/backend/all"
	_ "github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/config/configfile"
	rlog "github.com/rclone/rclone/fs/log"
	_ "github.com/rclone/rclone/fs/operations"
	_ "github.com/rclone/rclone/fs/sync"
	"github.com/rclone/rclone/librclone/librclone"
)

// cnc has rclone inside it as a library: no daemon, no socket, no second
// program to install. Calls go straight to rclone's remote-control
// methods in this process, so cloud logins and directory caches are
// reused for the whole session.

// rcLogFile, when set before StartRC, takes rclone's log so nothing it
// says lands on cnc's screen. Sync and mount leave it empty: their
// output belongs to the service manager's log.
var rcLogFile string

var rcOnce sync.Once

// RC is rclone running in this process.
type RC struct{}

// userCacheDir is where rclone puts its caches (os.UserCacheDir, plus
// "rclone"): ~/.cache/rclone on Linux, ~/Library/Caches/rclone on macOS.
func userCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "rclone")
}

// StartRC sets rclone up. The config file is the usual rclone one, or
// RCLONE_CONFIG when that is set; it is read again on every call, so a
// changed environment is followed.
func StartRC() (*RC, error) {
	rcOnce.Do(func() {
		rlog.InitLogging()
		accounting.Start(context.Background())
	})
	if rcLogFile != "" {
		if err := os.MkdirAll(filepath.Dir(rcLogFile), 0o700); err == nil {
			if f, err := os.OpenFile(rcLogFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
				rlog.Handler.SetOutput(func(_ slog.Level, text string) { f.WriteString(text) })
				rcLogFile = ""
			}
		}
	}
	if p, ok := os.LookupEnv("RCLONE_CONFIG"); ok {
		if err := config.SetConfigPath(p); err != nil {
			return nil, err
		}
	}
	if err := config.SetCacheDir(userCacheDir()); err != nil {
		return nil, err
	}
	configfile.Install()
	cache.Clear() // remotes opened under an earlier config
	if _, err := rpc("rc/noop", nil); err != nil {
		return nil, err
	}
	return &RC{}, nil
}

func (r *RC) Close() {}

func rpc(method string, in any) (json.RawMessage, error) {
	if in == nil {
		in = map[string]any{}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	out, status := librclone.RPC(method, string(body))
	if status != 200 {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal([]byte(out), &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("rclone: status %d", status)
		}
		return nil, errors.New(e.Error)
	}
	return json.RawMessage(out), nil
}

// Call runs one rc method with in as JSON and decodes the answer into out.
func (r *RC) Call(method string, in, out any) error {
	raw, err := rpc(method, in)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Async starts a long operation and returns its job id.
func (r *RC) Async(method string, in map[string]any) (int64, error) {
	in["_async"] = true
	var out struct {
		JobID int64 `json:"jobid"`
	}
	if err := r.Call(method, in, &out); err != nil {
		return 0, err
	}
	return out.JobID, nil
}

type JobStatus struct {
	Finished bool   `json:"finished"`
	Success  bool   `json:"success"`
	Error    string `json:"error"`
	Output   struct {
		Success *bool  `json:"success"` // operations/check: did everything match
		Status  string `json:"status"`
	} `json:"output"`
}

type Stats struct {
	Bytes        int64     `json:"bytes"`
	TotalBytes   int64     `json:"totalBytes"`
	Speed        float64   `json:"speed"`
	ETA          *float64  `json:"eta"`
	Transfers    int64     `json:"transfers"`
	Total        int64     `json:"totalTransfers"`
	Deletes      int64     `json:"deletes"`
	Errors       int64     `json:"errors"`
	Transferring []Running `json:"transferring"`
}

// Running is one file being transferred right now.
type Running struct {
	Name       string  `json:"name"`
	Size       int64   `json:"size"`
	Bytes      int64   `json:"bytes"`
	Percentage int     `json:"percentage"`
	Speed      float64 `json:"speed"`
}

func (r *RC) Job(id int64) (JobStatus, Stats, error) {
	var st JobStatus
	if err := r.Call("job/status", map[string]any{"jobid": id}, &st); err != nil {
		return st, Stats{}, err
	}
	var stats Stats
	r.Call("core/stats", map[string]any{"group": fmt.Sprintf("job/%d", id)}, &stats)
	return st, stats, nil
}

// Stop cancels a running job.
func (r *RC) Stop(id int64) error { return r.Call("job/stop", map[string]any{"jobid": id}, nil) }

// Types maps each linked cloud to its rclone type ("iclouddrive", "s3", ...).
func (r *RC) Types() map[string]string {
	var dump map[string]map[string]any
	r.Call("config/dump", nil, &dump)
	out := map[string]string{}
	for name, c := range dump {
		if t, ok := c["type"].(string); ok {
			out[name] = t
		}
	}
	return out
}

func (r *RC) Remotes() []string {
	var out struct {
		Remotes []string `json:"remotes"`
	}
	r.Call("config/listremotes", nil, &out)
	return out.Remotes
}
