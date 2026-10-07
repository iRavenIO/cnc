package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func agentDir() string { return filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents") }

func agentFile(label string) string { return filepath.Join(agentDir(), label+".plist") }

func launchDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func launchctl(args ...string) error {
	if out, err := exec.Command("launchctl", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// loadAgent (re)starts a LaunchAgent from its plist.
func loadAgent(label string) error {
	launchctl("bootout", launchDomain()+"/"+label) // not loaded yet is fine
	return launchctl("bootstrap", launchDomain(), agentFile(label))
}

// installServices writes the LaunchAgents: the mount of a cloud (macOS's
// own NFS client, so no extra software) and the sync timer, and loads them.
func installServices(self, remote string) error {
	logs := filepath.Join(os.Getenv("HOME"), "Library", "Logs")
	os.MkdirAll(agentDir(), 0o755)
	os.MkdirAll(logs, 0o755)
	agents := map[string]string{
		mountLabel(remote): launchdPlist(mountLabel(remote), []string{self, "mount", remote}, 0, true,
			filepath.Join(logs, "cnc-mount-"+remote+".log")),
		syncLabel: launchdPlist(syncLabel, []string{self, "sync"}, 300, false, filepath.Join(logs, "cnc-sync.log")),
	}
	for label, body := range agents {
		if err := os.WriteFile(agentFile(label), []byte(body), 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", agentFile(label))
	}
	for label := range agents {
		if err := loadAgent(label); err != nil {
			return err
		}
	}
	fmt.Printf("%s is mounted at %s and folders marked for sync are synced every 5 minutes.\n", remote, mountDir(remote))
	return nil
}

// pauseMount stops the mount's agent for a moment; resume loads it again.
func pauseMount(remote string) (resume func(), err error) {
	label := mountLabel(remote)
	if _, err := os.Stat(agentFile(label)); err != nil {
		return nil, fmt.Errorf("%s is not set up: run cnc setup %s", remote, remote)
	}
	if err := launchctl("bootout", launchDomain()+"/"+label); err != nil {
		return nil, err
	}
	return func() { launchctl("bootstrap", launchDomain(), agentFile(label)) }, nil
}
