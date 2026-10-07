package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

const usage = `cnc: two panes for your disk and your clouds, like Norton Commander

  cnc                open the commander (left: this folder, right: iCloud)
  cnc <left> [right] start in these places, e.g. cnc ~/Sites icloud:Documents
  cnc login [cloud]  link a cloud: iCloud, Google Drive, S3, Dropbox, OneDrive,
                     SFTP or any rclone service (asks which when not given)
  cnc setup [name]   mount a linked cloud (iCloud at ~/iCloud) and sync marked
                     folders every 5 minutes
  cnc sync           sync the marked folders now (what the timer runs)
  cnc status         show linked clouds and synced folders
`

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
	case "login":
		check(Login(name))
	case "setup":
		check(Setup(pickRemote(name)))
	case "sync":
		check(RunSync(func(s string) { fmt.Println(s) }))
	case "status":
		status()
	default:
		runUI(args)
	}
}

func runUI(args []string) {
	rc, err := StartRC()
	check(err)
	defer rc.Close()
	wd, _ := os.Getwd()
	left := Location{"", wd}
	right := Location{"", os.Getenv("HOME")}
	for _, r := range rc.Remotes() {
		if r == "icloud" {
			right = Location{"icloud", ""}
		}
	}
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
		fmt.Printf("  %s ⇄ %s  (%s)\n", p.Local, p.Remote, state)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "cnc:", err)
		os.Exit(1)
	}
}
