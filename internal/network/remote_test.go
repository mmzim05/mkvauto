package network

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseShares(t *testing.T) {
	out := "Disk|movies|Movie library\nDisk|ADMIN$|Remote Admin\n" +
		"IPC|IPC$|IPC Service\nDisk|Backup|\nWorkgroup|WORKGROUP|NAS\n"
	if got := strings.Join(parseShares(out), ","); got != "movies,Backup" {
		t.Fatalf("shares = %q", got)
	}
}

func TestIsRemote(t *testing.T) {
	for path, want := range map[string]bool{
		"smb://nas/movies": true, "SFTP://me@host/data": true, "nfs://nas/export": true,
		"/mnt/nas": false, "http://host/x": false, "": false,
	} {
		if got := IsRemote(path); got != want {
			t.Errorf("IsRemote(%q) = %v", path, got)
		}
	}
}

func TestServer(t *testing.T) {
	got, err := Server("sftp://me@NAS.local:2222/movies/new")
	if err != nil || got != "sftp://nas.local:2222" {
		t.Fatalf("Server = %q, %v", got, err)
	}
}

func TestConnectAnyway(t *testing.T) {
	out := "The identity of host cannot be verified.\n[1] Log In Anyway\n[2] Cancel\nChoice: "
	if got, ok := connectAnyway(out); !ok || got != "1" {
		t.Fatalf("connectAnyway = %q, %v", got, ok)
	}
	if _, ok := connectAnyway("[1] Cancel\nChoice: "); ok {
		t.Fatal("answered a question without an Anyway choice")
	}
}

func TestParseModTimes(t *testing.T) {
	out := "Wreck-It Ralph (2012)\t0\t(directory)\ttime::modified=1772723022 time::modified-usec=326562\n" +
		"bad line\n"
	times := parseModTimes(out)
	want := time.Unix(1772723022, 326562000)
	if len(times) != 1 || !times["Wreck-It Ralph (2012)"].Equal(want) {
		t.Fatalf("got %v", times)
	}
}

func TestLoginAnswersGioMountsQuestions(t *testing.T) {
	login := &Login{User: "mike", Domain: "HOME", Password: "pw"}
	passwords := 0
	for kind, want := range map[string]string{"User": "mike", "Domain": "HOME", "Password": "pw"} {
		if got, ok := answerPrompt(kind, "", login, &passwords); !ok || got != want {
			t.Errorf("%s: %q, %v; want %q", kind, got, ok, want)
		}
	}
	if _, ok := answerPrompt("Password", "", login, &passwords); ok {
		t.Error("answered a second password question: the server refused the first")
	}
}

func TestWithoutALoginTheUserQuestionIsRefused(t *testing.T) {
	passwords := 0
	if _, ok := answerPrompt("User", "", nil, &passwords); ok {
		t.Error("answered the user question with no login")
	}
	if got, ok := answerPrompt("Domain", "", nil, &passwords); !ok || got != "" {
		t.Errorf("domain: %q, %v; want an empty answer", got, ok)
	}
}

func TestMountFailuresAreSortedByWhatTheServerSaid(t *testing.T) {
	var loginErr *LoginError
	err := mountFailure("smb://nas/x", "nas", "Failed: Anonymous access denied", nil)
	if !errors.As(err, &loginErr) || loginErr.Refused {
		t.Errorf("anonymous refusal: %v; want a login needed", err)
	}
	err = mountFailure("smb://nas/x", "nas", "Login incorrect", &Login{})
	if !errors.As(err, &loginErr) || !loginErr.Refused {
		t.Errorf("bad password: %v; want a refused login", err)
	}
	if err := mountFailure("smb://nas/x", "nas", "Location is already mounted", nil); err != nil {
		t.Errorf("already mounted: %v; want none", err)
	}
	if err := mountFailure("smb://nas/x", "nas", "no route to host", nil); err == nil ||
		errors.As(err, &loginErr) {
		t.Errorf("other failure: %v; want a plain error", err)
	}
}
