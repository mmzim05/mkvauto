package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestComparesVersions(t *testing.T) {
	cases := []struct {
		version, than string
		newer         bool
	}{
		{"0.1.1", "0.1.0", true},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.99", true},
		{"0.1.0", "0.1.0", false},
		{"0.0.9", "0.1.0", false},
		{"0.2", "0.1.0", false},
		{"0.2.0-rc1", "0.1.0", false},
	}
	for _, c := range cases {
		if got := IsNewer(c.version, c.than); got != c.newer {
			t.Errorf("IsNewer(%q, %q) = %v", c.version, c.than, got)
		}
	}
}

func TestLatestFollowsReleaseRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v1.2.3", http.StatusFound)
	}))
	defer srv.Close()
	repoURL = srv.URL
	defer func() { repoURL = Repo }()
	got, err := Latest(context.Background())
	if err != nil || got != "1.2.3" {
		t.Fatalf("Latest = %q, %v; want 1.2.3", got, err)
	}
}

// archiveOf builds a release archive from name -> content.
func archiveOf(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zipped := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zipped)
	for name, content := range files {
		header := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)),
			Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "release.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractTakesOnlyTheBinaryAndPage(t *testing.T) {
	good := archiveOf(t, map[string]string{"mkvauto": "bin",
		"frontend/index.html": "<!DOCTYPE html>"})
	dir := t.TempDir()
	if err := extract(good, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "frontend", "index.html")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../evil", "frontend/../../evil", "other"} {
		bad := archiveOf(t, map[string]string{name: "x"})
		if err := extract(bad, t.TempDir()); err == nil {
			t.Errorf("extract accepted %q", name)
		}
	}
}

func TestApplyStagedSwapsInTheNewPage(t *testing.T) {
	web := filepath.Join(t.TempDir(), "web")
	for dir, content := range map[string]string{web: "old", web + ".next": "new"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.html"),
			[]byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := ApplyStaged([]string{web, "/nonexistent/web"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(web, "index.html"))
	if err != nil || string(got) != "new" {
		t.Fatalf("page = %q, %v; want the staged one", got, err)
	}
	for _, leftover := range []string{web + ".next", web + ".old"} {
		if _, err := os.Stat(leftover); err == nil {
			t.Errorf("%s left behind", leftover)
		}
	}
}

// releaseServer serves a release archive holding a stand-in binary that
// reports version, and its SHA-256, at the paths of a GitHub release.
func releaseServer(t *testing.T, version string, padding int) {
	t.Helper()
	script := "#!/bin/sh\necho 'mkvauto " + version + "'\n# " +
		string(bytes.Repeat([]byte("x"), padding)) + "\n"
	archive := archiveOf(t, map[string]string{"mkvauto": script})
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	name := workerAsset(version)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/download/v" + version + "/" + name:
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			// In pieces, so the download has steps to report.
			for start := 0; start < len(data); start += 1024 {
				w.Write(data[start:min(start+1024, len(data))])
			}
		case "/releases/download/v" + version + "/" + name + ".sha256":
			fmt.Fprintf(w, "%x  %s\n", sum, name)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	repoURL = srv.URL
	t.Cleanup(func() { repoURL = Repo })
}

func TestFetchReportsTheDownloadThenTheChecks(t *testing.T) {
	releaseServer(t, "9.9.9", 20000)
	var steps []Progress
	_, err := fetch(context.Background(), workerAsset("9.9.9"), "9.9.9", t.TempDir(),
		func(p Progress) { steps = append(steps, p) })
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) < 2 || steps[0].Stage != Downloading || steps[0].Total == 0 {
		t.Fatalf("steps %+v; want the download first, with its total", steps)
	}
	last := steps[len(steps)-1]
	if last.Stage != Checking {
		t.Fatalf("last step %+v; want checking", last)
	}
	end := steps[len(steps)-2]
	if end.Stage != Downloading || end.Done != end.Total {
		t.Fatalf("end of the download %+v; want all bytes in", end)
	}
}

func TestFetchOfAWrongChecksumReportsNoInstall(t *testing.T) {
	releaseServer(t, "9.9.9", 10)
	old := repoURL
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Ext(r.URL.Path) == ".sha256" {
			fmt.Fprint(w, "deadbeef  x\n")
			return
		}
		resp, err := http.Get(old + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer resp.Body.Close()
		io.Copy(w, resp.Body)
	}))
	defer bad.Close()
	repoURL = bad.URL
	if _, err := fetch(context.Background(), workerAsset("9.9.9"), "9.9.9", t.TempDir(), nil); err == nil {
		t.Fatal("a release whose checksum does not match was accepted")
	}
}
