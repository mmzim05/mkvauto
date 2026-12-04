package network

import (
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
