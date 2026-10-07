package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func macAppInstalled(app string) bool {
	for _, dir := range []string{"/Applications", "/System/Applications/Utilities", os.Getenv("HOME") + "/Applications"} {
		if _, err := os.Stat(dir + "/" + app + ".app"); err == nil {
			return true
		}
	}
	return false
}

// openTerminal opens a new window in Ghostty, iTerm or Terminal.
func openTerminal(argv []string) error {
	c := macTerminal(macAppInstalled, argv)
	if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %s", c[0], strings.TrimSpace(string(out)))
	}
	return nil
}
