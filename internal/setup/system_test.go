package setup

import (
	"github.com/mmzim/mkvauto/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModuleLoadsAtBoot(t *testing.T) {
	dir := t.TempDir()
	old := modulesLoadDirs
	modulesLoadDirs = []string{dir}
	defer func() { modulesLoadDirs = old }()

	if moduleLoadsAtBoot("sg") {
		t.Fatal("empty folder reported sg as loaded at boot")
	}
	os.WriteFile(filepath.Join(dir, "other.conf"), []byte("# comment\nloop\n"), 0644)
	if moduleLoadsAtBoot("sg") {
		t.Fatal("a file naming another module counted")
	}
	os.WriteFile(filepath.Join(dir, "sg.conf"), []byte("# sg\n  sg  \n"), 0644)
	if !moduleLoadsAtBoot("sg") {
		t.Fatal("sg.conf not found")
	}
}

func TestModuleCheckStates(t *testing.T) {
	mods, conf := t.TempDir(), t.TempDir()
	oldMods, oldConf := sysModuleDir, modulesLoadDirs
	sysModuleDir, modulesLoadDirs = mods, []string{conf}
	defer func() { sysModuleDir, modulesLoadDirs = oldMods, oldConf }()

	c := moduleCheck(true)
	if c.OK || !strings.Contains(c.Fix, "modprobe sg") {
		t.Fatalf("module not loaded: %+v", c)
	}
	os.MkdirAll(filepath.Join(mods, "sg"), 0755)
	if inContainer() {
		t.Skip("running in a container: boot persistence is not checked there")
	}
	c = moduleCheck(true)
	if c.OK || !strings.Contains(c.Detail, "gone after a restart") {
		t.Fatalf("loaded but not persistent: %+v", c)
	}
	os.WriteFile(filepath.Join(conf, "sg.conf"), []byte("sg\n"), 0644)
	if c = moduleCheck(true); !c.OK {
		t.Fatalf("loaded and persistent: %+v", c)
	}
}

func TestDriveChecks(t *testing.T) {
	dir := t.TempDir()
	readable := filepath.Join(dir, "sr0")
	os.WriteFile(readable, nil, 0644)
	locked := filepath.Join(dir, "sr1")
	os.WriteFile(locked, nil, 0000)
	checks := driveChecks([]string{readable, locked, filepath.Join(dir, "sr9")})
	if !checks[0].OK {
		t.Errorf("readable drive failed: %+v", checks[0])
	}
	if os.Geteuid() != 0 && checks[1].OK {
		t.Errorf("unreadable drive passed: %+v", checks[1])
	}
	if checks[2].OK || !strings.Contains(checks[2].Detail, "does not exist") {
		t.Errorf("missing drive: %+v", checks[2])
	}
}

func TestPackageCommands(t *testing.T) {
	arch := distroInfo{ID: "endeavouros", IDLike: "arch"}
	if got := strings.Join(arch.packageCommand("handbrake"), " "); got != "pacman -S --needed --noconfirm handbrake-cli" {
		t.Errorf("arch handbrake: %q", got)
	}
	if arch.packageCommand("makemkv") != nil {
		t.Error("makemkv is not in the distribution repositories")
	}
	ubuntu := distroInfo{ID: "ubuntu", IDLike: "debian"}
	if got := ubuntu.installHint("ffmpeg"); got != "sudo apt-get install -y ffmpeg" {
		t.Errorf("ubuntu ffmpeg hint: %q", got)
	}
	if got := ubuntu.installHint("tesseract"); got != "sudo apt-get install -y tesseract-ocr tesseract-ocr-eng" {
		t.Errorf("ubuntu tesseract hint: %q", got)
	}
	if got := strings.Join(arch.packageCommand("ddrescue"), " "); got != "pacman -S --needed --noconfirm ddrescue" {
		t.Errorf("arch ddrescue: %q", got)
	}
	if got := ubuntu.installHint("7zip"); got != "sudo apt-get install -y 7zip" {
		t.Errorf("ubuntu 7zip hint: %q", got)
	}
	if !strings.Contains(arch.installHint("makemkv"), "yay") {
		t.Error("arch makemkv hint should name the AUR")
	}
	if (distroInfo{}).packageCommand("handbrake") != nil {
		t.Error("unknown distribution got an install command")
	}
}

func TestEnsureConfigWritesDefaultsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	created, err := EnsureConfig(path, Defaults{RawDir: "/r", EncodedDir: "/e"})
	if err != nil || !created {
		t.Fatalf("first run: created %v, %v", created, err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`raw_dir: "/r"`, `encoded_dir: "/e"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config lacks %q:\n%s", want, data)
		}
	}
	os.WriteFile(path, []byte("raw_dir: kept\n"), 0644)
	if created, _ := EnsureConfig(path, Defaults{}); created {
		t.Error("existing config was replaced")
	}
	if data, _ := os.ReadFile(path); string(data) != "raw_dir: kept\n" {
		t.Errorf("existing config changed: %s", data)
	}
}

func TestDefaultConfigLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := EnsureConfig(path, Defaults{RawDir: "/r", EncodedDir: "/e"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("the generated config does not load: %v", err)
	}
	if cfg.RawDir != "/r" || cfg.EncodedDir != "/e" {
		t.Errorf("dirs = %q, %q", cfg.RawDir, cfg.EncodedDir)
	}
}

func TestFfmpegWithoutLibvmafFailsTheCheck(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncat <<'EOF2'\n T.C scale V->V Scale the input video size.\n ... xpsnr N->V Calculate the XPSNR.\nEOF2\n"
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	c := ffmpegCheck(distroInfo{}, false)
	if c.OK || !strings.Contains(c.Detail, "libvmaf") || strings.Contains(c.Detail, "xpsnr") {
		t.Errorf("%+v", c)
	}
}

// fakePython is a python that imports every module the first argument after
// -c names unless the module is listed in missing.
func fakePython(t *testing.T, missing string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "python")
	script := "#!/bin/sh\ncase \"$*\" in *\"import " + missing + "\"*) exit 1;; esac\nexit 0\n"
	if missing == "" {
		script = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPythonWithoutOpencvFailsTheCheckAndTorchIsOnlyOptional(t *testing.T) {
	t.Setenv("MKVAUTO_PYTHON", fakePython(t, "cv2"))
	py := pythonCheck()
	if py.OK || !strings.Contains(py.Detail, "cv2") || py.Fix == "" {
		t.Fatalf("python check %+v", py)
	}
	t.Setenv("MKVAUTO_PYTHON", fakePython(t, "torch"))
	if c := pythonCheck(); !c.OK {
		t.Fatalf("python with opencv should pass: %+v", c)
	}
	cv := cvvdpCheck()
	if cv.OK || !cv.Optional || !strings.Contains(cv.Detail, "torch") {
		t.Fatalf("cvvdp check %+v", cv)
	}
	if got := Failing([]Check{cv}); len(got) != 0 {
		t.Errorf("an optional check failing is not a failure: %v", got)
	}
}

func TestNoPythonIsSaidPlainly(t *testing.T) {
	t.Setenv("MKVAUTO_PYTHON", "/nonexistent/python")
	if c := pythonCheck(); c.OK || !strings.Contains(c.Detail, "not found") {
		t.Fatalf("%+v", c)
	}
}

func TestMissingSvtAv1EncAppFailsTheCheckWithTheBuildScript(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := svtav1Check()
	if c.OK || !strings.Contains(c.Fix, "build-svtav1.sh") {
		t.Fatalf("%+v", c)
	}
}
