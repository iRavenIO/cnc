package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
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

// openCacheDir holds cloud files downloaded to be opened. It is on disk,
// not in /tmp (RAM on most Linux systems, where a big video does not fit),
// and only this user can read it.
func openCacheDir() string {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		base = filepath.Join(os.Getenv("HOME"), ".cache")
	}
	return filepath.Join(base, "cnc", "open")
}

// tempCopyPath is where a cloud file is downloaded to be opened.
func tempCopyPath(l Location) string {
	return filepath.Join(openCacheDir(), l.Remote, filepath.FromSlash(l.Path))
}

// haveTempCopy reports whether a complete, current download is already
// there: same size and same time as the file in the cloud.
func haveTempCopy(l Location, size int64, mod time.Time) bool {
	st, err := os.Stat(tempCopyPath(l))
	if err != nil || st.Size() != size {
		return false
	}
	d := st.ModTime().Sub(mod)
	return d < 2*time.Second && d > -2*time.Second
}

// roomFor says why a download of size bytes into dir would not fit.
func roomFor(dir string, size int64) error {
	var fsSt syscall.Statfs_t
	if err := syscall.Statfs(dir, &fsSt); err != nil {
		return nil // cannot tell: let the download try
	}
	free := int64(fsSt.Bavail) * int64(fsSt.Bsize)
	if free < size+256<<20 {
		return fmt.Errorf("not enough space to download it: %s free, %s needed", humanSize(free), humanSize(size))
	}
	return nil
}

// cleanOpenCache removes downloads not used for a day.
func cleanOpenCache() {
	dir := openCacheDir()
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && time.Since(time.Unix(st.Atim.Unix())) < 24*time.Hour {
				return nil // opened recently
			}
			os.Remove(p)
		}
		return nil
	})
}
