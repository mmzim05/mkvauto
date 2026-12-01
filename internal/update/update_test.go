package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
