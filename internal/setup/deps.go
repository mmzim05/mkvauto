package setup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Dependency describes a required binary and how to install it per distro.
type Dependency struct {
	Binary      string // executable name checked via exec.LookPath
	DisplayName string // human-friendly name
}

var requiredDeps = []Dependency{
	{Binary: "makemkvcon", DisplayName: "MakeMKV"},
	{Binary: "HandBrakeCLI", DisplayName: "HandBrake CLI"},
}

// CheckAndInstallDeps finds any missing binaries and offers to install them.
// Returns an error only if a required binary is still missing after the user declined or install failed.
func CheckAndInstallDeps() error {
	var missing []Dependency
	for _, dep := range requiredDeps {
		if _, err := exec.LookPath(dep.Binary); err != nil {
			missing = append(missing, dep)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	distro := detectDistro()

	fmt.Println()
	fmt.Println("The following required programs were not found:")
	for _, d := range missing {
		fmt.Printf("  • %s (%s)\n", d.DisplayName, d.Binary)
	}
	fmt.Println()

	for _, dep := range missing {
		cmds := installCommands(distro, dep.Binary)
		if len(cmds) == 0 {
			printManualInstallHint(dep)
			continue
		}

		fmt.Printf("Install %s automatically? [Y/n]: ", dep.DisplayName)
		answer := readLine()
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer != "" && answer != "y" && answer != "yes" {
			printManualInstallHint(dep)
			continue
		}

		fmt.Printf("Installing %s…\n", dep.DisplayName)
		for _, args := range cmds {
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Printf("  Install command failed: %v\n", err)
				printManualInstallHint(dep)
				break
			}
		}

		// Verify install succeeded
		if _, err := exec.LookPath(dep.Binary); err != nil {
			fmt.Printf("  %s still not found after install. Please install it manually.\n", dep.Binary)
			printManualInstallHint(dep)
		} else {
			fmt.Printf("  %s installed successfully.\n\n", dep.DisplayName)
		}
	}

	// Final check — return an error if anything is still missing
	return CheckDeps()
}

// CheckDeps returns an error if a required binary is missing, without prompting.
func CheckDeps() error {
	for _, dep := range requiredDeps {
		if _, err := exec.LookPath(dep.Binary); err != nil {
			return fmt.Errorf("%s (%s) is required but not installed", dep.DisplayName, dep.Binary)
		}
	}
	return nil
}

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
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.Trim(strings.TrimSpace(parts[1]), "\"")
		switch key {
		case "ID":
			info.ID = strings.ToLower(val)
		case "ID_LIKE":
			info.IDLike = strings.ToLower(val)
		}
	}
	return info
}

func (d distroInfo) isArchBased() bool {
	return d.ID == "arch" || strings.Contains(d.IDLike, "arch") ||
		d.ID == "manjaro" || d.ID == "endeavouros" || d.ID == "garuda"
}

func (d distroInfo) isDebianBased() bool {
	return d.ID == "ubuntu" || d.ID == "debian" || d.ID == "linuxmint" ||
		d.ID == "pop" || strings.Contains(d.IDLike, "debian") || strings.Contains(d.IDLike, "ubuntu")
}

func (d distroInfo) isFedoraBased() bool {
	return d.ID == "fedora" || d.ID == "rhel" || d.ID == "centos" ||
		strings.Contains(d.IDLike, "fedora") || strings.Contains(d.IDLike, "rhel")
}

func (d distroInfo) isOpenSUSE() bool {
	return d.ID == "opensuse" || d.ID == "opensuse-leap" || d.ID == "opensuse-tumbleweed" ||
		strings.Contains(d.IDLike, "suse")
}

// installCommands returns an ordered list of commands to run to install the given binary.
// Each inner slice is one command+args. Returns nil when no known install method exists.
func installCommands(distro distroInfo, binary string) [][]string {
	switch binary {
	case "makemkvcon":
		if distro.isArchBased() {
			// Prefer yay, fall back to paru
			if _, err := exec.LookPath("yay"); err == nil {
				return [][]string{{"yay", "-S", "--noconfirm", "makemkv"}}
			}
			if _, err := exec.LookPath("paru"); err == nil {
				return [][]string{{"paru", "-S", "--noconfirm", "makemkv"}}
			}
			// Neither AUR helper found — try pacman (makemkv may be in community)
			return [][]string{{"sudo", "pacman", "-S", "--noconfirm", "makemkv"}}
		}
		if distro.isDebianBased() {
			// MakeMKV doesn't have an official apt repo; try the community PPA on Ubuntu
			if distro.ID == "ubuntu" || distro.ID == "linuxmint" || distro.ID == "pop" {
				return [][]string{
					{"sudo", "add-apt-repository", "-y", "ppa:heyarje/makemkv-beta"},
					{"sudo", "apt", "update"},
					{"sudo", "apt", "install", "-y", "makemkv-bin", "makemkv-oss"},
				}
			}
		}
		// No known automatic method for this distro
		return nil

	case "HandBrakeCLI":
		if distro.isArchBased() {
			return [][]string{{"sudo", "pacman", "-S", "--noconfirm", "handbrake-cli"}}
		}
		if distro.isDebianBased() {
			return [][]string{{"sudo", "apt", "install", "-y", "handbrake-cli"}}
		}
		if distro.isFedoraBased() {
			return [][]string{{"sudo", "dnf", "install", "-y", "HandBrake-cli"}}
		}
		if distro.isOpenSUSE() {
			return [][]string{{"sudo", "zypper", "install", "-y", "HandBrake"}}
		}
		return nil
	}
	return nil
}

func printManualInstallHint(dep Dependency) {
	fmt.Printf("  Please install %s manually:\n", dep.DisplayName)
	switch dep.Binary {
	case "makemkvcon":
		fmt.Println("    https://www.makemkv.com/download/")
		fmt.Println("    Arch AUR: yay -S makemkv")
	case "HandBrakeCLI":
		fmt.Println("    https://handbrake.fr/downloads2.php")
		fmt.Println("    Arch: sudo pacman -S handbrake-cli")
		fmt.Println("    Ubuntu/Debian: sudo apt install handbrake-cli")
	}
	fmt.Println()
}

func readLine() string {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	return scanner.Text()
}
