package network

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Network folders are mounted in user space through GVFS (gio mount), so
// any kind GVFS has a backend for works the same way: an address such as
// smb://host/share/folder, sftp://user@host/folder or nfs://host/export is
// mounted, then used through its local FUSE path under
// /run/user/<uid>/gvfs. GVFS needs a backend package per kind (gvfs-smb,
// gvfs-nfs; sftp and ftp come with gvfs; gvfs-dav, gvfs-afp).

// Schemes are the network address kinds GVFS can mount.
var Schemes = []string{"smb", "nfs", "sftp", "ftp", "ftps", "dav", "davs", "afp"}

// mountTimeout bounds mounting one address, login included.
const mountTimeout = 45 * time.Second

// IsRemote reports whether path is a network address (Schemes).
func IsRemote(path string) bool {
	scheme, _, ok := strings.Cut(path, "://")
	if !ok {
		return false
	}
	scheme = strings.ToLower(scheme)
	for _, known := range Schemes {
		if scheme == known {
			return true
		}
	}
	return false
}

// Login is what a network server asks for. Domain is only for SMB (blank:
// the server's default workgroup).
type Login struct {
	User     string `json:"user"`
	Domain   string `json:"domain,omitempty"`
	Password string `json:"password"`
}

// LoginError means the server wants a login: none is saved for it, or the
// saved one was refused (Refused).
type LoginError struct {
	Server  string
	Refused bool
}

func (e *LoginError) Error() string {
	if e.Refused {
		return "login needed: " + e.Server + " refused the user name or password"
	}
	return "login needed: " + e.Server + " asks for a user name and password"
}

// logins keeps the saved logins, by server (scheme://host[:port]), in a
// file of the user's only (0600); they never leave this machine.
var logins struct {
	sync.Mutex
	path string
}

// UseLoginFile sets where logins are saved (beside the config file).
func UseLoginFile(path string) {
	logins.Lock()
	logins.path = path
	logins.Unlock()
}

func readLogins() (map[string]Login, error) {
	saved := map[string]Login{}
	if logins.path == "" {
		return saved, nil
	}
	data, err := os.ReadFile(logins.path)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read network logins: %w", err)
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("read network logins: %w", err)
	}
	return saved, nil
}

func savedLogin(server string) (Login, bool) {
	logins.Lock()
	defer logins.Unlock()
	saved, err := readLogins()
	if err != nil {
		return Login{}, false
	}
	login, ok := saved[server]
	return login, ok
}

func saveLogin(server string, login Login) error {
	logins.Lock()
	defer logins.Unlock()
	if logins.path == "" {
		return errors.New("no file to save network logins in")
	}
	saved, err := readLogins()
	if err != nil {
		return err
	}
	saved[server] = login
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logins.path), 0o700); err != nil {
		return err
	}
	// Written whole through a private temporary file, so the file is never
	// readable by others nor half written.
	temp := logins.path + ".new"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return fmt.Errorf("save network login: %w", err)
	}
	return os.Rename(temp, logins.path)
}

// Server is an address's server, the key its login is saved under:
// scheme://host[:port], without user or path.
func Server(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not a network address like smb://host/share", address)
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}

// Resolve mounts a network address (GVFS) when it is not mounted yet or its
// mount went stale (stale.go), with the server's saved login, and returns
// its local path.
func Resolve(address string) (string, error) {
	if local, err := localPath(address); err == nil {
		if !Stale(probe(local)) {
			return local, nil
		}
		// Mounted but dead: mount it afresh, like an address not mounted.
		if err := unmount(address); err != nil {
			return "", err
		}
	}
	server, err := Server(address)
	if err != nil {
		return "", err
	}
	login, ok := savedLogin(server)
	var with *Login
	if ok {
		with = &login
	}
	if err := mountAddress(address, server, with); err != nil {
		return "", err
	}
	return localPath(address)
}

// mountAddress is mount; tests replace it.
var mountAddress = mount

// LogIn mounts address with login and, once the server takes it, saves it
// for the server. It returns the local path.
func LogIn(address string, login Login) (string, error) {
	server, err := Server(address)
	if err != nil {
		return "", err
	}
	if err := mount(address, server, &login); err != nil {
		return "", err
	}
	if err := saveLogin(server, login); err != nil {
		return "", err
	}
	return localPath(address)
}

// localPath is the FUSE path of a mounted address (gio info's "local
// path"); an address that is not mounted has none.
func localPath(address string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := gio(ctx, "info", "-a", "standard::type", address)
	if err != nil {
		return "", fmt.Errorf("%s is not mounted", address)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, "local path: "); ok {
			return strings.TrimSpace(path), nil
		}
	}
	return "", fmt.Errorf("%s has no local path (is gvfs-fuse running?)", address)
}

// gioPrompt matches the questions gio mount asks on its terminal: User,
// Domain and Password (with a default in brackets), and Choice for a
// question such as an unknown SSH host key.
var gioPrompt = regexp.MustCompile(`(User|Domain|Password|Choice)( \[[^\]]*\])?: $`)

// gioChoice matches a numbered answer gio offers to a question.
var gioChoice = regexp.MustCompile(`(?m)^\[(\d+)\] (.*)$`)

// mount mounts the volume holding address with gio mount, answering its
// prompts from login. Without a login it mounts as anonymous (an SMB
// guest share, anonymous FTP); a server that still asks for a password
// gives a LoginError, as does one that refuses the login.
func mount(address, server string, login *Login) error {
	ctx, cancel := context.WithTimeout(context.Background(), mountTimeout)
	defer cancel()
	args := []string{"mount"}
	if login == nil {
		args = append(args, "--anonymous")
	}
	cmd := exec.CommandContext(ctx, "gio", append(args, address)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	reader, writer := io.Pipe()
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gio mount: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		writer.Close()
		done <- err
	}()

	var output strings.Builder
	var loginErr *LoginError
	passwords := 0
	buffered := bufio.NewReader(reader)
	chunk := make([]byte, 4096)
	for {
		n, readErr := buffered.Read(chunk)
		output.Write(chunk[:n])
		if match := gioPrompt.FindStringSubmatch(output.String()); match != nil {
			answer, ok := answerPrompt(match[1], output.String(), login,
				&passwords)
			if !ok {
				loginErr = &LoginError{Server: server, Refused: passwords > 1}
				stdin.Close()
				cancel()
			} else if _, err := io.WriteString(stdin, answer+"\n"); err != nil {
				cancel()
			}
			// The prompt is answered: the next one comes after it.
			output.Reset()
		}
		if readErr != nil {
			break
		}
	}
	err = <-done
	if loginErr != nil {
		return loginErr
	}
	if err != nil {
		text := strings.TrimSpace(output.String())
		if ctx.Err() == context.DeadlineExceeded {
			text = "no answer from " + server
		}
		return mountFailure(address, server, text, login)
	}
	return nil
}

// answerPrompt answers one question of gio mount (kind: User, Domain,
// Password or Choice; output is what it printed). ok is false when the
// login cannot answer it: none was given, or the password was asked for
// again, so the server refused it. passwords counts the password questions
// so far.
func answerPrompt(kind, output string, login *Login, passwords *int) (answer string, ok bool) {
	switch kind {
	case "User":
		if login == nil {
			return "", false
		}
		return login.User, true
	case "Domain":
		if login == nil {
			return "", true
		}
		return login.Domain, true
	case "Password":
		*passwords++
		if login == nil || *passwords > 1 {
			return "", false
		}
		return login.Password, true
	case "Choice":
		return connectAnyway(output)
	}
	return "", true
}

// mountFailure is the error for a gio mount that failed with text: nil
// when the volume was mounted already, a LoginError when the server wants
// a login or refused it.
func mountFailure(address, server, text string, login *Login) error {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "already mounted") {
		return nil
	}
	// Refused as anonymous (SMB says so; others deny the login).
	if strings.Contains(lower, "anonymous access denied") ||
		strings.Contains(lower, "login incorrect") ||
		strings.Contains(lower, "permission denied") && login == nil {
		return &LoginError{Server: server, Refused: login != nil}
	}
	return fmt.Errorf("mount %s: %s", address, text)
}

// connectAnyway answers a question gio mount asks with its "… Anyway"
// choice: an SSH server whose host key is not known yet is trusted on
// first use, as a user clicking through would.
func connectAnyway(output string) (string, bool) {
	for _, choice := range gioChoice.FindAllStringSubmatch(output, -1) {
		if strings.Contains(strings.ToLower(choice[2]), "anyway") {
			return choice[1], true
		}
	}
	return "", false
}

// SMBShares lists the disk shares of an SMB host, with its saved login
// when there is one, else as guest. Hidden shares (name$) are left out.
func SMBShares(host string) ([]string, error) {
	login, ok := savedLogin("smb://" + strings.ToLower(host))
	if !ok {
		return smbShares(host, nil)
	}
	return smbShares(host, &login)
}

// LogInSMBHost lists an SMB host's shares with login and saves the login
// once the host takes it.
func LogInSMBHost(host string, login Login) ([]string, error) {
	shares, err := smbShares(host, &login)
	if err != nil {
		return nil, err
	}
	return shares, saveLogin("smb://"+strings.ToLower(host), login)
}

func smbShares(host string, login *Login) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"-L", "//" + host, "-g"}
	cmd := exec.CommandContext(ctx, "smbclient")
	if login != nil {
		args = append(args, "-U", login.User)
		if login.Domain != "" {
			args = append(args, "-W", login.Domain)
		}
		// The password goes through the environment, never the
		// command line others can read.
		cmd.Env = append(os.Environ(), "PASSWD="+login.Password)
	} else {
		args = append(args, "-N")
	}
	cmd.Args = append(cmd.Args, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := string(out)
		if strings.Contains(text, "NT_STATUS_LOGON_FAILURE") ||
			strings.Contains(text, "NT_STATUS_ACCESS_DENIED") {
			return nil, &LoginError{Server: "smb://" + host, Refused: login != nil}
		}
		return nil, fmt.Errorf("list the shares of %s (or type smb://%s/share): %s",
			host, host, lastLine(text))
	}
	return parseShares(string(out)), nil
}

// parseShares reads the disk shares from smbclient -g output, leaving out
// hidden ones (name$, such as IPC$ and admin shares).
func parseShares(out string) []string {
	shares := []string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "|")
		if len(fields) >= 2 && fields[0] == "Disk" &&
			!strings.HasSuffix(fields[1], "$") {
			shares = append(shares, fields[1])
		}
	}
	return shares
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return lines[len(lines)-1]
}

// ModTimes gives the modification time of every folder in the folder at
// a network address, by name, in one request (gio list): through the GVFS
// mount each entry costs a round trip of its own, and Go's os.ReadDir
// asks every entry's type that way (24 s for 62 folders over a VPN).
func ModTimes(address string) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gio", "list",
		"-a", "time::modified,time::modified-usec", address).Output()
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", address, err)
	}
	return parseModTimes(string(out)), nil
}

// parseModTimes reads gio list lines: name, size and type, then the
// attributes, separated by tabs. Only folders ("(directory)") count.
func parseModTimes(out string) map[string]time.Time {
	times := map[string]time.Time{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 4 || fields[2] != "(directory)" {
			continue
		}
		var seconds, micros int64
		for _, attr := range strings.Fields(fields[len(fields)-1]) {
			key, value, _ := strings.Cut(attr, "=")
			switch key {
			case "time::modified":
				seconds, _ = strconv.ParseInt(value, 10, 64)
			case "time::modified-usec":
				micros, _ = strconv.ParseInt(value, 10, 64)
			}
		}
		if seconds > 0 {
			times[fields[0]] = time.Unix(seconds, micros*1000)
		}
	}
	return times
}
