package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	tea "github.com/charmbracelet/bubbletea"
)

const usage = `cnc: two panes for your disk and your clouds, like Norton Commander

  cnc                open the commander (left: this folder, right: iCloud)
  cnc <left> [right] start in these places, e.g. cnc ~/Sites icloud:Documents
  cnc login [cloud]  link a cloud: iCloud, Google Drive, S3, Dropbox, OneDrive,
                     SFTP or any rclone service (asks which when not given)
  cnc setup [name]   mount a linked cloud (iCloud at ~/iCloud) and sync marked
                     folders every 5 minutes (systemd on Linux, launchd on a Mac)
  cnc sync           sync the marked folders now (what the timer runs)
  cnc status         show linked clouds and synced folders
  cnc --version      print the version
`

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	args := os.Args[1:]
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	name := ""
	if len(args) > 1 {
		name = args[1]
	}
	switch cmd {
	case "-h", "--help", "help":
		fmt.Print(usage)
	case "-v", "--version", "version":
		fmt.Println("cnc", version)
	case "login":
		check(Login(name))
	case "setup":
		check(Setup(pickRemote(cloudName(name))))
	case "sync":
		rc, err := StartRC()
		check(err)
		check(RunSync(rc, func(s string) { fmt.Println(s) }))
	case "mount": // what the mount service runs
		if name == "" {
			check(fmt.Errorf("usage: cnc mount <cloud>"))
		}
		check(Mount(name))
	case "status":
		status()
	default:
		runUI(args)
	}
}

// quietRclone sends rclone's log to a file, so it never lands on the
// screen of an interactive command.
func quietRclone() {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".cache")
	}
	rcLogFile = filepath.Join(dir, "cnc", "rclone.log")
}

func runUI(args []string) {
	quietRclone()
	rc, err := StartRC()
	check(err)
	defer rc.Close()
	wd, _ := os.Getwd()
	left := Location{"", wd}
	right := defaultRight(runtime.GOOS, os.Getenv("HOME"), rc.Remotes())
	if len(args) > 0 {
		left = parseLoc(args[0], wd)
	}
	if len(args) > 1 {
		right = parseLoc(args[1], wd)
	}
	p := tea.NewProgram(newModel(rc, left, right), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		rc.Close()
		check(err)
	}
}

// parseLoc reads "remote:path" or a local path.
func parseLoc(s, wd string) Location {
	for i, c := range s {
		if c == '/' {
			break
		}
		if c == ':' && i > 0 {
			return Location{s[:i], trimSlashes(s[i+1:])}
		}
	}
	if len(s) > 0 && s[0] == '~' {
		s = os.Getenv("HOME") + s[1:]
	}
	if len(s) == 0 || s[0] != '/' {
		s = wd + "/" + s
	}
	return Location{"", cleanPath(s)}
}

// pickRemote is the cloud to set up: the one named, the only one, or the
// one chosen.
func pickRemote(name string) string {
	if name != "" {
		return name
	}
	rc, err := StartRC()
	check(err)
	rs := rc.Remotes()
	rc.Close()
	switch len(rs) {
	case 0:
		check(fmt.Errorf("no cloud linked yet: run cnc login"))
	case 1:
		return rs[0]
	}
	fmt.Println("Which cloud?")
	for i, r := range rs {
		fmt.Printf("  %d) %s\n", i+1, r)
	}
	var n int
	fmt.Print("Number: ")
	fmt.Scan(&n)
	if n < 1 || n > len(rs) {
		check(fmt.Errorf("no such cloud"))
	}
	return rs[n-1]
}

func status() {
	rc, err := StartRC()
	check(err)
	defer rc.Close()
	fmt.Println("Clouds:")
	for _, r := range rc.Remotes() {
		line := "  " + r + ":"
		if age, ok := LoginAge(r); ok {
			line += fmt.Sprintf("  linked %d days ago", int(age.Hours()/24))
			if r == "icloud" && age.Hours() > 25*24 {
				line += " (Apple asks again at 30: cnc login)"
			}
		}
		if mounted(r) {
			line += "  mounted at " + mountDir(r)
		}
		fmt.Println(line)
	}
	fmt.Println("Synced folders:")
	for _, p := range LoadPairs() {
		state := "waiting for first sync"
		if !p.LastRun.IsZero() {
			state = "last synced " + p.LastRun.Format("2 Jan 15:04")
		}
		if p.LastErr != "" {
			state += ", error: " + p.LastErr
		}
		fmt.Printf("  %s ⇄ %s  (%s)\n", p.Path1, p.Path2, state)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "cnc:", err)
		os.Exit(1)
	}
}
