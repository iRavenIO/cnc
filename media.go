package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Opening files: each kind in a fitting app, in its own window, detached
// from cnc so nothing it prints lands on cnc's screen. Cloud files are
// downloaded to a temporary folder first (with progress), then opened.

type fileKind int

const (
	kindOther fileKind = iota
	kindVideo
	kindAudio
	kindImage
	kindText
	kindPDF
)

var kindExt = map[fileKind][]string{
	kindVideo: {".mp4", ".mkv", ".mov", ".avi", ".webm", ".m4v", ".wmv", ".flv", ".mpg", ".mpeg", ".3gp", ".ts"},
	kindAudio: {".mp3", ".m4a", ".flac", ".wav", ".ogg", ".opus", ".aac", ".wma", ".aiff", ".alac"},
	kindImage: {".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".heic", ".heif", ".avif", ".svg"},
	kindText: {".txt", ".md", ".log", ".json", ".yaml", ".yml", ".toml", ".ini", ".conf", ".csv", ".xml", ".html", ".css",
		".js", ".ts", ".go", ".py", ".rs", ".c", ".h", ".cpp", ".java", ".kt", ".swift", ".sh", ".lua", ".sql", ".env"},
	kindPDF: {".pdf"},
}

func kindOf(name string) fileKind {
	ext := strings.ToLower(filepath.Ext(name))
	for k, exts := range kindExt {
		for _, e := range exts {
			if e == ext {
				return k
			}
		}
	}
	return kindOther
}

// appCommand is how a file of this kind opens. Images get the other
// images of the folder too, so the viewer can go back and forth.
func appCommand(path string, k fileKind) []string {
	name := filepath.Base(path)
	switch k {
	case kindVideo, kindAudio:
		if _, err := exec.LookPath("mpv"); err == nil {
			// --profile=fast keeps rendering light, which matters in a VM.
			return []string{"mpv", "--force-window=yes", "--profile=fast", "--hwdec=auto-safe",
				"--title=" + name + "  (q closes)", "--", path}
		}
	case kindImage:
		if _, err := exec.LookPath("imv"); err == nil {
			return append([]string{"imv", "-n", path, "--"}, siblingsOfKind(path, kindImage)...)
		}
	}
	return []string{"xdg-open", path}
}

// siblingsOfKind lists the files of a kind next to path, in name order.
func siblingsOfKind(path string, k fileKind) []string {
	dir := filepath.Dir(path)
	des, err := os.ReadDir(dir)
	if err != nil {
		return []string{path}
	}
	var out []string
	for _, d := range des {
		if !d.IsDir() && kindOf(d.Name()) == k {
			out = append(out, filepath.Join(dir, d.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// launch starts an app in its own session with no terminal attached.
func launch(argv []string) (*exec.Cmd, error) {
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		devnull.Close()
		return nil, err
	}
	go func() { cmd.Wait(); devnull.Close() }()
	return cmd, nil
}

// tempCopyPath is where a cloud file is downloaded to be opened.
func tempCopyPath(l Location) string {
	return filepath.Join(os.TempDir(), "cnc", l.Remote, filepath.FromSlash(l.Path))
}

// haveTempCopy reports whether a complete download is already there.
func haveTempCopy(l Location, size int64) bool {
	st, err := os.Stat(tempCopyPath(l))
	return err == nil && st.Size() == size
}
