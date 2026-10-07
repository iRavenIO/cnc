package main

import "os"

func mountTable() []mountEntry {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil
	}
	return parseProcMounts(string(data))
}
