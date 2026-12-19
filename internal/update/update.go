// Package update finds new mkvauto releases on GitHub and installs them
// over the running copy, the way Ommata does.
//
// The newest version is where releases/latest redirects to. A release
// carries mkvauto-<version>-linux-x86_64.tar.gz (the desktop binary and
// frontend/) and its .sha256. Installing downloads and checks both,
// extracts beside the binary, makes sure the new binary starts and reports
// the expected version, then renames it over the old one. The running
// process keeps its open copy, so rips and encodes go on; the new page
// files wait in <web dir>.next until the next start (ApplyStaged), so the
// running backend never serves a page made for a newer one. Workers
// install the worker build of a release (InstallWorker) when their main
// server asks.
//
// Only a copy installed in the user's home updates itself: a system
// package (under /usr) updates with the system, and a source checkout
// (go.mod beside the binary) with git.
package update

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Version is this build's version; scripts/release.sh tags releases with it.
const Version = "0.3.0"

// Repo is the GitHub repository releases come from.
const Repo = "https://github.com/mmzim05/mkvauto"

// repoURL is Repo, replaced by tests with a local server, and by
// MKVAUTO_UPDATE_URL (a server laid out like GitHub's releases) to try
// an update end to end.
var repoURL = Repo

func init() {
	if url := os.Getenv("MKVAUTO_UPDATE_URL"); url != "" {
		repoURL = strings.TrimSuffix(url, "/")
	}
}

// Ways a copy can be installed (Kind).
const (
	KindSelf    = "self"    // in the user's home: updates itself
	KindPackage = "package" // under /usr: updates with the system
	KindSource  = "source"  // a git checkout: updates with git
)

// checkTimeout and downloadTimeout bound the requests to GitHub.
const (
	checkTimeout    = 15 * time.Second
	downloadTimeout = 10 * time.Minute
)

// ReleaseURL is the release page of version.
func ReleaseURL(version string) string {
	return Repo + "/releases/tag/v" + version
}

// Latest returns the newest release's version, from where releases/latest
// redirects (…/releases/tag/vX.Y.Z).
func Latest(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead,
		repoURL+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("check for updates: %w", err)
	}
	resp.Body.Close()
	_, version, found := strings.Cut(resp.Header.Get("Location"), "/tag/v")
	if !found || parse(version) == nil {
		return "", errors.New("no release found")
	}
	return version, nil
}

// IsNewer reports whether version is a later X.Y.Z than than.
func IsNewer(version, than string) bool {
	a, b := parse(version), parse(than)
	if a == nil || b == nil {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// parse splits "X.Y.Z" into numbers, or returns nil.
func parse(version string) []int {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return nil
	}
	numbers := make([]int, 3)
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil
		}
		numbers[i] = n
	}
	return numbers
}

// Kind says how the running copy was installed; webDir is the page folder
// it serves.
func Kind(webDir string) string {
	exe, err := executable()
	if err != nil {
		return KindPackage
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return KindSource
	}
	if strings.HasPrefix(exe, "/usr/") || strings.HasPrefix(webDir, "/usr/") {
		return KindPackage
	}
	return KindSelf
}

func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// asset is the release file for version on this machine.
func asset(version string) string {
	return fmt.Sprintf("mkvauto-%s-linux-%s.tar.gz", version, arch())
}

// workerAsset is the release file of the worker build for version: the
// headless binary alone, built on the Docker image's Debian so it runs
// there and on newer systems.
func workerAsset(version string) string {
	return fmt.Sprintf("mkvauto-worker-%s-linux-%s.tar.gz", version, arch())
}

func arch() string {
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
}

// Install downloads version and puts it in place: the binary at once, the
// page files in webDir.next for the next start.
func Install(ctx context.Context, version, webDir string) error {
	if kind := Kind(webDir); kind != KindSelf {
		return fmt.Errorf("this copy is a %s install; update it that way", kind)
	}
	return replaceBinary(ctx, asset(version), version,
		func(extracted string) error {
			next := webDir + ".next"
			if err := os.RemoveAll(next); err != nil {
				return err
			}
			if err := move(filepath.Join(extracted, "frontend"), next); err != nil {
				return fmt.Errorf("stage the new page: %w", err)
			}
			return nil
		}, nil)
}

// InstallWorker puts the worker build of version over the running binary,
// wherever it is installed (in the Docker image, /usr/local/bin). The
// caller starts it in place of itself. report hears the steps (may be nil).
func InstallWorker(ctx context.Context, version string, report func(Progress)) error {
	return replaceBinary(ctx, workerAsset(version), version, nil, report)
}

// Stage names a step of installing a release.
type Stage string

// The steps of an install, in order; a worker adds Restarting once it
// starts the new binary.
const (
	Downloading Stage = "downloading"
	Checking    Stage = "checking"
	Installing  Stage = "installing"
	Restarting  Stage = "restarting"
)

// Progress says how an install is going: its step and, while downloading,
// how many bytes of Total (0 when unknown) are in.
type Progress struct {
	Stage Stage `json:"stage"`
	Done  int64 `json:"done,omitempty"`
	Total int64 `json:"total,omitempty"`
}

// tell reports progress when somebody listens.
func tell(report func(Progress), p Progress) {
	if report != nil {
		report(p)
	}
}

// replaceBinary downloads the release file name of version next to the
// running binary and renames its binary over it. stage, when set, first
// puts the rest of the release in place; it gets the unpacked folder.
// report, when set, hears each step and the download's bytes.
func replaceBinary(ctx context.Context, name, version string,
	stage func(extracted string) error, report func(Progress)) (err error) {
	exe, err := executable()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(exe), ".mkvauto-update-")
	if err != nil {
		return fmt.Errorf("update folder: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()

	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	extracted, err := fetch(ctx, name, version, work, report)
	if err != nil {
		return err
	}
	tell(report, Progress{Stage: Installing})
	if stage != nil {
		if err := stage(extracted); err != nil {
			return err
		}
	}
	if err := os.Rename(filepath.Join(extracted, "mkvauto"), exe); err != nil {
		return fmt.Errorf("replace the binary: %w", err)
	}
	return nil
}

// fetch downloads the release file name of version into work, checks its
// SHA-256, unpacks it and makes sure its binary starts and reports
// version. It returns the folder it unpacked into.
func fetch(ctx context.Context, name, version, work string, report func(Progress)) (string, error) {
	base := repoURL + "/releases/download/v" + version + "/" + name
	archive := filepath.Join(work, name)
	if err := download(ctx, base, archive, report); err != nil {
		return "", err
	}
	tell(report, Progress{Stage: Checking})
	if err := checkSum(ctx, base+".sha256", archive); err != nil {
		return "", err
	}
	extracted := filepath.Join(work, "files")
	if err := extract(archive, extracted); err != nil {
		return "", err
	}
	if err := checkStarts(ctx, filepath.Join(extracted, "mkvauto"), version); err != nil {
		return "", err
	}
	return extracted, nil
}

// ApplyStaged swaps in page files an update left beside each web dir; it
// runs at start, before the page is served.
func ApplyStaged(webDirs []string) error {
	var errs []error
	for _, dir := range webDirs {
		next := dir + ".next"
		if _, err := os.Stat(filepath.Join(next, "index.html")); err != nil {
			continue
		}
		old := dir + ".old"
		if err := os.RemoveAll(old); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(dir, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(next, dir); err != nil {
			errs = append(errs, os.Rename(old, dir), err)
			continue
		}
		errs = append(errs, os.RemoveAll(old))
	}
	return errors.Join(errs...)
}

// download saves url to path.
func download(ctx context.Context, url, path string, report func(Progress)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", filepath.Base(path), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", filepath.Base(path), resp.Status)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	progress := &countingWriter{report: report, total: resp.ContentLength}
	if _, err := io.Copy(io.MultiWriter(file, progress), resp.Body); err != nil {
		file.Close()
		return fmt.Errorf("download %s: %w", filepath.Base(path), err)
	}
	return file.Close()
}

// countingWriter reports the bytes written to it as a download's
// progress, at most every progressEvery and once more at the end.
type countingWriter struct {
	report func(Progress)
	total  int64
	done   int64
	last   time.Time
}

// progressEvery is the pause between two reports of a download.
const progressEvery = time.Second

func (w *countingWriter) Write(p []byte) (int, error) {
	w.done += int64(len(p))
	if w.report != nil && (w.last.IsZero() || time.Since(w.last) >= progressEvery ||
		w.done == w.total) {
		w.last = time.Now()
		w.report(Progress{Stage: Downloading, Done: w.done, Total: max(w.total, 0)})
	}
	return len(p), nil
}

// checkSum compares path with the SHA-256 the release publishes at url.
func checkSum(ctx context.Context, url, path string) error {
	sumFile := path + ".sha256"
	if err := download(ctx, url, sumFile, nil); err != nil {
		return err
	}
	text, err := os.ReadFile(sumFile)
	if err != nil {
		return err
	}
	want, _, _ := strings.Cut(strings.TrimSpace(string(text)), " ")
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("the download is damaged (SHA-256 %s, want %s)", got, want)
	}
	return nil
}

// extract unpacks the release archive into dir. It only accepts the
// binary and frontend/ files, with no path leaving dir.
func extract(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(bufio.NewReader(file))
	if err != nil {
		return fmt.Errorf("read the update: %w", err)
	}
	defer unzipped.Close()
	files := tar.NewReader(unzipped)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the update: %w", err)
		}
		name := filepath.Clean(header.Name)
		if name != "mkvauto" && name != "frontend" &&
			!strings.HasPrefix(name, "frontend/") {
			return fmt.Errorf("unexpected file %q in the update", header.Name)
		}
		target := filepath.Join(dir, name)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeFile(target, files, header.FileInfo().Mode()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected entry %q in the update", header.Name)
		}
	}
}

func writeFile(path string, from io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, from); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// checkStarts runs the new binary with --version and expects it to say
// "mkvauto <version>".
func checkStarts(ctx context.Context, binary, version string) error {
	out, err := exec.CommandContext(ctx, binary, "--version").Output()
	if err != nil {
		return fmt.Errorf("the new version does not start: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != "mkvauto "+version {
		return fmt.Errorf("the download reports %q, not mkvauto %s", got, version)
	}
	return nil
}

// move renames from to to, copying when they are on different disks.
func move(from, to string) error {
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	err := filepath.WalkDir(from, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		source, err := os.Open(path)
		if err != nil {
			return err
		}
		defer source.Close()
		return writeFile(target, source, info.Mode())
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(to))
	}
	return os.RemoveAll(from)
}
