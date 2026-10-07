package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// cnc drives rclone through its remote-control daemon. One daemon serves
// the whole session, so cloud logins and directory caches are reused, and
// it listens on a socket in the private runtime directory: nothing else on
// the machine can talk to it, and no password ever shows up in a process
// list.

type RC struct {
	sock string
	cmd  *exec.Cmd
	http *http.Client
}

func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return os.TempDir()
}

func StartRC() (*RC, error) {
	if _, err := exec.LookPath("rclone"); err != nil {
		return nil, errors.New("rclone is not installed (pacman -S rclone)")
	}
	sock := filepath.Join(runtimeDir(), fmt.Sprintf("cnc-%d.sock", os.Getpid()))
	os.Remove(sock)
	cmd := exec.Command("rclone", "rcd", "--rc-addr", "unix://"+sock, "--rc-no-auth")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r := &RC{sock: sock, cmd: cmd, http: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}},
	}}
	for i := 0; i < 100; i++ {
		if r.Call("rc/noop", nil, nil) == nil {
			return r, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.Close()
	return nil, errors.New("rclone did not start")
}

func (r *RC) Close() {
	if r.cmd != nil && r.cmd.Process != nil {
		r.cmd.Process.Signal(syscall.SIGTERM)
		r.cmd.Wait()
	}
	os.Remove(r.sock)
}

// Call runs one rc method with in as JSON and decodes the answer into out.
func (r *RC) Call(method string, in, out any) error {
	if in == nil {
		in = map[string]any{}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, err := r.http.Post("http://rclone/"+method, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return errors.New(e.Error)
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
