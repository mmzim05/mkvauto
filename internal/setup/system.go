package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/tools"
)

// Check is one requirement of the machine that mkvauto needs: a program,
// a kernel module, access to a drive. The window shows every failing check
// with a fix button (CanFix) or the command that fixes it (Fix).
type Check struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Fix is a command the user can run themselves.
	Fix string `json:"fix,omitempty"`
	// CanFix means FixCheck(ID) can do it with a desktop password prompt.
	CanFix bool `json:"can_fix"`
	// Optional means a failure only costs a nicety: Failing leaves it out.
	Optional bool `json:"optional,omitempty"`
}

// CheckOptions say what to check: the configured programs and drives.
type CheckOptions struct {
	MakeMKV   string // makemkvcon binary (default "makemkvcon")
	HandBrake string // HandBrakeCLI binary (default "HandBrakeCLI")
	Drives    []string
}

// Where the sg module is looked for; variables so tests can point them at
// temporary folders.
var (
	sysModuleDir    = "/sys/module"
	modulesLoadDirs = []string{"/etc/modules-load.d", "/run/modules-load.d",
		"/usr/lib/modules-load.d"}
	sgConfPath = "/etc/modules-load.d/mkvauto-sg.conf"
)

// RunChecks runs every check. It never prompts and never changes anything.
func RunChecks(opts CheckOptions) []Check {
	if opts.MakeMKV == "" {
		opts.MakeMKV = "makemkvcon"
	}
	if opts.HandBrake == "" {
		opts.HandBrake = "HandBrakeCLI"
	}
	distro := detectDistro()
	canFix := canElevate()
	checks := []Check{
		programCheck("makemkv", "MakeMKV", opts.MakeMKV, distro, false),
		programCheck("handbrake", "HandBrake", opts.HandBrake, distro, canFix),
		ffmpegCheck(distro, canFix),
		grav1synthCheck(),
		svtav1Check(),
		pythonCheck(),
		cvvdpCheck(),
		tesseractCheck(distro, canFix),
		recoveryToolCheck("ddrescue", "ddrescue", "ddrescue", distro, canFix),
		recoveryToolCheck("7zip", "7-Zip", "7z", distro, canFix),
		moduleCheck(canFix),
	}
	return append(checks, driveChecks(opts.Drives)...)
}

// Failing returns the checks that did not pass.
func Failing(checks []Check) []Check {
	var bad []Check
	for _, c := range checks {
		if !c.OK && !c.Optional {
			bad = append(bad, c)
		}
	}
	return bad
}

func programCheck(id, name, binary string, d distroInfo, canFix bool) Check {
	c := Check{ID: id, Name: name}
	if path, err := exec.LookPath(binary); err == nil {
		c.OK, c.Detail = true, path
		return c
	}
	c.Detail = fmt.Sprintf("%s is not installed", binary)
	c.Fix = d.installHint(id)
	c.CanFix = canFix && d.packageCommand(id) != nil
	return c
}

func ffmpegCheck(d distroInfo, canFix bool) Check {
	c := Check{ID: "ffmpeg", Name: "ffmpeg (picks encoder settings per movie)"}
	_, errFF := exec.LookPath("ffmpeg")
	_, errProbe := exec.LookPath("ffprobe")
	if errFF == nil && errProbe == nil {
		if missing := missingFilters(); len(missing) > 0 {
			// Without libvmaf the encoder tuning scores nothing and keeps the
			// rules' CRF (Home Alone 2 came out at 30 GB of 22 GB, #119).
			c.Detail = "this ffmpeg has no " + strings.Join(missing, " and ") +
				" filter: the encoder tuning cannot score its trial encodes and keeps the rules' CRF"
			c.Fix = "put an ffmpeg build with libvmaf and xpsnr first on PATH (the service's PATH too)"
			return c
		}
		c.OK, c.Detail = true, "found, with libvmaf and xpsnr"
		return c
	}
	c.Detail = "ffmpeg and ffprobe are needed to inspect movies"
	c.Fix = d.installHint("ffmpeg")
	c.CanFix = canFix && d.packageCommand("ffmpeg") != nil
	return c
}

// missingFilters lists the ffmpeg filters the encoder tuning scores with
// that this ffmpeg lacks.
func missingFilters() []string {
	out, err := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if err != nil {
		return nil // not our business here: the program check says it
	}
	var missing []string
	for _, name := range []string{"libvmaf", "xpsnr"} {
		if !regexp.MustCompile(`(?m)^\s*\S+\s+` + name + `\s`).Match(out) {
			missing = append(missing, name)
		}
	}
	return missing
}

// grav1synthCheck covers the program that writes the film's grain table.
// Without it the encoder keeps the real grain or synthesises its own, which
// costs bits (Home Alone 2, #119).
func grav1synthCheck() Check {
	c := Check{ID: "grav1synth", Name: "grav1synth (writes the film's grain table)"}
	if path, err := tools.Grav1synth(); err == nil {
		c.OK, c.Detail = true, path
		return c
	}
	c.Detail = "not found: no grain table, so the encoder keeps the real grain or its own (larger files)"
	c.Fix = "go generate ./internal/tools (builds it, needs cargo, clang, ffmpeg headers), or put a grav1synth on PATH"
	return c
}

// tesseractCheck covers Tesseract and its English data, one of the two
// OCR engines that read picture subtitles into text. Without it the other
// engine (PP-OCR, downloaded on first use) reads them alone.
func tesseractCheck(d distroInfo, canFix bool) Check {
	c := Check{ID: "tesseract",
		Name: "Tesseract (reads picture subtitles into text)"}
	out, err := exec.Command("tesseract", "--list-langs").Output()
	switch {
	case err != nil:
		c.Detail = "not installed: subtitles are read with one OCR engine instead of two"
	case !regexp.MustCompile(`(?m)^eng$`).Match(out):
		c.Detail = "the English language data is missing"
	default:
		c.OK, c.Detail = true, "found, with English"
		return c
	}
	c.Fix = d.installHint("tesseract")
	c.CanFix = canFix && d.packageCommand("tesseract") != nil
	return c
}

// recoveryToolCheck covers a program that recovering a damaged disc needs:
// ddrescue images the disc and 7-Zip unpacks the image. Without them a
// damaged disc cannot be recovered; every other rip works.
func recoveryToolCheck(id, name, binary string, d distroInfo, canFix bool) Check {
	c := Check{ID: id, Name: name + " (recovers damaged discs)"}
	if path, err := exec.LookPath(binary); err == nil {
		c.OK, c.Detail = true, "found at "+path
		return c
	}
	c.Detail = "not installed: a damaged disc cannot be recovered"
	c.Fix = d.installHint(id)
	c.CanFix = canFix && d.packageCommand(id) != nil
	return c
}

// moduleCheck covers the sg kernel module MakeMKV needs to talk to drives:
// it must be loaded now, and (outside a container) set to load at boot.
func moduleCheck(canFix bool) Check {
	c := Check{ID: "sg", Name: "Drive access module (sg)"}
	loaded := dirExists(filepath.Join(sysModuleDir, "sg"))
	switch {
	case !loaded:
		c.Detail = "the sg kernel module is not loaded, so MakeMKV cannot see any drive"
		c.Fix = "sudo modprobe sg && echo sg | sudo tee /etc/modules-load.d/mkvauto-sg.conf"
		c.CanFix = canFix
	case inContainer():
		c.OK, c.Detail = true, "loaded on the host"
	case !moduleLoadsAtBoot("sg"):
		c.Detail = "the sg module is loaded now but will be gone after a restart"
		c.Fix = "echo sg | sudo tee /etc/modules-load.d/mkvauto-sg.conf"
		c.CanFix = canFix
	default:
		c.OK, c.Detail = true, "loaded, and set to load at boot"
	}
	return c
}

// moduleLoadsAtBoot reports whether a modules-load.d file names the module.
func moduleLoadsAtBoot(module string) bool {
	for _, dir := range modulesLoadDirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				if strings.TrimSpace(line) == module {
					return true
				}
			}
		}
	}
	return false
}

// driveChecks: each configured drive must exist and be readable by this
// user. An empty drive opens fine, so no disc is needed to test it.
func driveChecks(drives []string) []Check {
	var checks []Check
	for _, drive := range drives {
		c := Check{ID: "drive:" + drive, Name: "Drive " + drive}
		f, err := os.OpenFile(drive, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		switch {
		case err == nil:
			f.Close()
			c.OK, c.Detail = true, "readable"
		case errors.Is(err, os.ErrNotExist):
			c.Detail = drive + " does not exist: check that the drive is connected"
		case errors.Is(err, os.ErrPermission):
			c.Detail = fmt.Sprintf("this user may not read %s", drive)
			c.Fix, c.CanFix = driveAccessFix(drive)
		default:
			c.Detail = err.Error()
		}
		checks = append(checks, c)
	}
	return checks
}

// driveAccessFix says how to get read access to a drive: join the group
// that owns it (a new login is needed), or in a container, add that group.
func driveAccessFix(drive string) (string, bool) {
	info, err := os.Stat(drive)
	if err != nil {
		return "", false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	group := fmt.Sprint(stat.Gid)
	if g, err := user.LookupGroupId(group); err == nil {
		group = g.Name
	}
	if inContainer() {
		return fmt.Sprintf("start the container with --group-add %d (the group that owns %s)", stat.Gid, drive), false
	}
	return fmt.Sprintf("sudo usermod -aG %s $USER, then log out and back in", group), canElevate()
}

// FixCheck repairs a failing check with a desktop password prompt (polkit).
// The commands are fixed; only the user and group names, checked below, vary.
func FixCheck(id string, opts CheckOptions) error {
	if !canElevate() {
		return errors.New("fixing needs a desktop session with polkit (pkexec); run the command shown instead")
	}
	d := detectDistro()
	switch {
	case id == "sg":
		return pkexec("sh", "-c",
			"modprobe sg && printf 'sg\\n' > "+sgConfPath)
	case id == "handbrake" || id == "ffmpeg" || id == "tesseract" ||
		id == "ddrescue" || id == "7zip":
		cmd := d.packageCommand(id)
		if cmd == nil {
			return fmt.Errorf("no automatic install for %s on this system", id)
		}
		return pkexec(cmd...)
	case strings.HasPrefix(id, "drive:"):
		drive := strings.TrimPrefix(id, "drive:")
		info, err := os.Stat(drive)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("cannot tell which group owns the drive")
		}
		g, err := user.LookupGroupId(fmt.Sprint(stat.Gid))
		if err != nil {
			return err
		}
		u, err := user.Current()
		if err != nil {
			return err
		}
		if !safeName.MatchString(g.Name) || !safeName.MatchString(u.Username) {
			return errors.New("unusual user or group name; run the command shown instead")
		}
		return pkexec("usermod", "-aG", g.Name, u.Username)
	}
	return fmt.Errorf("nothing to fix for %q", id)
}

var safeName = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

func pkexec(args ...string) error {
	out, err := exec.Command("pkexec", args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// canElevate reports whether a password prompt can be shown: not in a
// container, a desktop session, and polkit's pkexec installed.
func canElevate() bool {
	if inContainer() {
		return false
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	_, err := exec.LookPath("pkexec")
	return err == nil
}

func inContainer() bool {
	return fileExists("/.dockerenv") || fileExists("/run/.containerenv")
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// --- Distributions ---

// distroInfo holds relevant fields from /etc/os-release.
type distroInfo struct {
	ID     string // e.g. "arch", "ubuntu", "fedora"
	IDLike string // e.g. "arch", "debian"
}

func detectDistro() distroInfo {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return distroInfo{}
	}
	info := distroInfo{}
	for _, line := range strings.Split(string(data), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), "\"")
		switch strings.TrimSpace(key) {
		case "ID":
			info.ID = strings.ToLower(val)
		case "ID_LIKE":
			info.IDLike = strings.ToLower(val)
		}
	}
	return info
}

func (d distroInfo) is(names ...string) bool {
	for _, n := range names {
		if d.ID == n || strings.Contains(" "+d.IDLike+" ", " "+n+" ") {
			return true
		}
	}
	return false
}

// packageCommand is the command (run as root) that installs a program from
// the distribution's own repositories, or nil if there is none. MakeMKV is
// not in them, so it is never installed this way.
func (d distroInfo) packageCommand(id string) []string {
	var arch, debian, fedora, suse []string
	switch id {
	case "handbrake":
		arch, debian = []string{"handbrake-cli"}, []string{"handbrake-cli"}
		fedora, suse = []string{"HandBrake-cli"}, []string{"HandBrake-cli"}
	case "ffmpeg":
		arch, debian = []string{"ffmpeg"}, []string{"ffmpeg"}
		fedora, suse = []string{"ffmpeg-free"}, []string{"ffmpeg"}
	case "tesseract":
		arch = []string{"tesseract", "tesseract-data-eng"}
		debian = []string{"tesseract-ocr", "tesseract-ocr-eng"}
		fedora = []string{"tesseract", "tesseract-langpack-eng"}
		suse = []string{"tesseract-ocr", "tesseract-ocr-traineddata-english"}
	case "ddrescue":
		arch, debian = []string{"ddrescue"}, []string{"gddrescue"}
		fedora, suse = []string{"ddrescue"}, []string{"gddrescue"}
	case "7zip":
		arch, debian = []string{"7zip"}, []string{"7zip"}
		fedora, suse = []string{"7zip"}, []string{"7zip"}
	default:
		return nil
	}
	switch {
	case d.is("arch"):
		return append([]string{"pacman", "-S", "--needed", "--noconfirm"}, arch...)
	case d.is("debian", "ubuntu"):
		return append([]string{"apt-get", "install", "-y"}, debian...)
	case d.is("fedora", "rhel"):
		return append([]string{"dnf", "install", "-y"}, fedora...)
	case d.is("suse", "opensuse"):
		return append([]string{"zypper", "--non-interactive", "install"}, suse...)
	}
	return nil
}

// installHint is the command a user runs to install a program by hand.
func (d distroInfo) installHint(id string) string {
	if id == "makemkv" {
		switch {
		case d.is("arch"):
			return "yay -S makemkv   (it is in the AUR)"
		case d.is("ubuntu"):
			return "sudo add-apt-repository ppa:heyarje/makemkv-beta && sudo apt install makemkv-bin makemkv-oss"
		}
		return "see https://www.makemkv.com/download/"
	}
	if cmd := d.packageCommand(id); cmd != nil {
		return "sudo " + strings.Join(cmd, " ")
	}
	return "install " + id + " with your package manager"
}

// pythonCheck covers the python the denoise tuning measures with (optical
// flow needs opencv). Without it the denoise search cannot run, so the
// film is not denoised.
func pythonCheck() Check {
	c := Check{ID: "python", Name: "Python with opencv and numpy (denoise tuning)"}
	py := profile.PythonCommand()
	path, err := exec.LookPath(py)
	if err != nil {
		c.Detail = py + " not found: the denoise tuning cannot run, the film is not denoised"
		c.Fix = "install python3, then pip install opencv-python-headless numpy (in a virtual environment: set MKVAUTO_PYTHON to its python)"
		return c
	}
	lacking, err := profile.PythonLacks(context.Background(), path, "cv2", "numpy")
	if err != nil || len(lacking) > 0 {
		c.Detail = path + " cannot import " + strings.Join(lacking, ", ") + ": the denoise tuning cannot run, the film is not denoised"
		c.Fix = "pip install opencv-python-headless numpy (in a virtual environment: set MKVAUTO_PYTHON to its python)"
		return c
	}
	c.OK, c.Detail = true, path
	return c
}

// cvvdpCheck covers ColorVideoVDP (and torch under it), the planned judge
// of visible detail loss. Optional: until it is in use the tuning judges
// with the flow-aligned detail measure alone.
func cvvdpCheck() Check {
	c := Check{ID: "cvvdp", Name: "ColorVideoVDP with torch (optional, judges visible detail loss)", Optional: true}
	py, err := exec.LookPath(profile.PythonCommand())
	if err != nil {
		c.Detail = "python not found; the tuning uses the flow-aligned detail measure alone"
		c.Fix = "pip install torch torchvision git+https://github.com/gfxdisp/ColorVideoVDP (module cvvdp is pycvvdp)"
		return c
	}
	lacking, err := profile.PythonLacks(context.Background(), py, "torch", "pycvvdp")
	if err != nil || len(lacking) > 0 {
		c.Detail = "cannot import " + strings.Join(lacking, ", ") + "; the tuning uses the flow-aligned detail measure alone"
		c.Fix = "pip install torch torchvision git+https://github.com/gfxdisp/ColorVideoVDP"
		return c
	}
	c.OK, c.Detail = true, py
	return c
}

// svtav1Check covers SvtAv1EncApp, which the final encode pipes ffmpeg into
// (the tuned film is denoised per scene and never goes through HandBrake's
// filters). Without it the tuned encode cannot run.
func svtav1Check() Check {
	c := Check{ID: "svtav1", Name: "SvtAv1EncApp (final tuned encode)"}
	path, err := exec.LookPath("SvtAv1EncApp")
	if err != nil {
		c.Detail = "not found: the tuned final encode cannot run"
		c.Fix = "scripts/build-svtav1.sh (builds mainline SVT-AV1 into ~/.local/bin, needs git, cmake, nasm and a compiler), or put SvtAv1EncApp on PATH"
		return c
	}
	out, _ := exec.Command(path, "--version").Output()
	c.OK, c.Detail = true, path+" ("+strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])+")"
	return c
}
