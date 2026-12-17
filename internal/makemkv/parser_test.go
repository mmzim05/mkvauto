package makemkv

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// uhdUnknownKey is makemkvcon output for a UHD disc whose AACS volume key
// MakeMKV does not have.
const uhdUnknownKey = `MSG:1005,0,1,"MakeMKV v2.0.0 linux(x64-release) started","%1 started","MakeMKV v2.0.0 linux(x64-release)"
MSG:1011,0,1,"Using LibreDrive mode (v06.3 id=866A98CB9C4E)","%1","Using LibreDrive mode (v06.3 id=866A98CB9C4E)"
MSG:3007,0,0,"Using direct disc access mode","Using direct disc access mode"
MSG:5050,0,2,"Evaluation version, 30 day(s) out of 30 remaining","Evaluation version, %1 day(s) out of %2 remaining","30","30"
MSG:3348,16908288,2,"The AACS dump file \"file:///config/.MakeMKV/MKB20.tgz\" was successfully sent for analysis","The %1 dump file \"%2\" was successfully sent for analysis","AACS","file:///config/.MakeMKV/MKB20.tgz"
MSG:3303,16777216,0,"The volume key is unknown for this disc - video can't be decrypted","The volume key is unknown for this disc - video can't be decrypted"
MSG:5010,0,0,"Failed to open disc","Failed to open disc"
TCOUNT:0`

func TestParseMessage(t *testing.T) {
	line := `MSG:3348,16908288,2,"The AACS dump file \"file:///x.tgz\" was sent","The %1 dump file \"%2\" was sent","AACS","file:///x.tgz"`
	msg, ok := ParseMessage(line)
	want := `The AACS dump file "file:///x.tgz" was sent`
	if !ok || msg.Code != 3348 || msg.Text != want {
		t.Fatalf("ParseMessage = %+v, %v; want code 3348, %q", msg, ok, want)
	}
	if _, ok := ParseMessage(`CINFO:2,0,"Disc"`); ok {
		t.Fatal("ParseMessage accepted a non-MSG line")
	}
}

func TestNoTitlesErrorExplainsUnknownKey(t *testing.T) {
	result, err := ParseInfo(uhdUnknownKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Titles) != 0 {
		t.Fatalf("got %d titles, want 0", len(result.Titles))
	}
	var noTitles *NoTitlesError
	if !errors.As(error(result.noTitlesError()), &noTitles) {
		t.Fatal("noTitlesError did not return a *NoTitlesError")
	}
	got := noTitles.Error()
	if !strings.Contains(got, "The volume key is unknown for this disc") ||
		!strings.Contains(got, "Failed to open disc") {
		t.Errorf("error %q does not give MakeMKV's reason", got)
	}
	if !noTitles.KeyUnknown {
		t.Error("KeyUnknown not set for message 3303")
	}
	if strings.Contains(got, "Evaluation version") ||
		strings.Contains(got, "LibreDrive") {
		t.Errorf("error %q includes routine messages", got)
	}
}

func TestInstallKeyDB(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if HasKeyDB() {
		t.Fatal("HasKeyDB true before install")
	}
	if err := InstallKeyDB([]byte("<html>not a key file</html>")); err == nil {
		t.Fatal("InstallKeyDB accepted a non-KEYDB file")
	}
	entry := "; comment\n0x0123456789ABCDEF0123456789ABCDEF01234567 = " +
		"KPOP DEMON HUNTERS | D | 2025-06-20 | V | 0x00\n"
	if err := InstallKeyDB([]byte(entry)); err != nil {
		t.Fatalf("InstallKeyDB: %v", err)
	}
	if !HasKeyDB() {
		t.Fatal("HasKeyDB false after install")
	}
}

func TestSetKeyValidates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, bad := range []string{"", "0x0123456789ABCDEF", "T-ab\"cd", "T-ab\ncd"} {
		if err := SetKey(bad); err == nil {
			t.Errorf("SetKey(%q) accepted an invalid key", bad)
		}
	}
	if err := SetKey(" T-Abc@12_x-Y "); err != nil {
		t.Fatalf("SetKey(beta key): %v", err)
	}
	if key, _ := GetCurrentKey(); key != "T-Abc@12_x-Y" {
		t.Errorf("stored key = %q, want T-Abc@12_x-Y", key)
	}
}

func TestInstallKeyDBFromZip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entry := "0x0123456789ABCDEF0123456789ABCDEF01234567 = TEST | D | 2025\n"
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("keydb.cfg")
	w.Write([]byte(entry))
	zw.Close()
	if err := InstallKeyDB(buf.Bytes()); err != nil {
		t.Fatalf("InstallKeyDB(zip): %v", err)
	}
	path, _ := KeyDBPath()
	if got, _ := os.ReadFile(path); string(got) != entry {
		t.Errorf("installed %q, want the zipped keydb.cfg", got)
	}

	buf.Reset()
	zw = zip.NewWriter(&buf)
	w, _ = zw.Create("readme.txt")
	w.Write([]byte("nothing here"))
	zw.Close()
	if err := InstallKeyDB(buf.Bytes()); err == nil {
		t.Error("InstallKeyDB accepted a zip without keydb.cfg")
	}
}

func TestParseInfoOutputFileName(t *testing.T) {
	output := `TINFO:5,2,0,"title"
TINFO:5,9,0,"1:16:02"
TINFO:5,27,0,"title_t05.mkv"`
	result, err := ParseInfo(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Titles) != 1 || result.Titles[0].OutputFileName != "title_t05.mkv" {
		t.Fatalf("titles = %+v, want output file title_t05.mkv", result.Titles)
	}
}

func TestParseInfoDiscType(t *testing.T) {
	cases := []struct {
		name, size, want string
	}{
		{"uhd", "3840x2160", "UHD Blu-ray"},
		{"bluray", "1920x1080", "Blu-ray"},
	}
	for _, tc := range cases {
		output := `CINFO:1,6209,"Blu-ray disc"
TINFO:0,9,0,"1:36:02"
SINFO:0,0,1,6201,"Video"
SINFO:0,0,19,0,"` + tc.size + `"`
		result, err := ParseInfo(output)
		if err != nil {
			t.Fatal(err)
		}
		if result.DiscType != tc.want {
			t.Errorf("%s: DiscType = %q, want %q", tc.name, result.DiscType, tc.want)
		}
	}
}

func TestRipOutcomeReportsUnreadableDisc(t *testing.T) {
	var o ripOutcome
	for _, line := range []string{
		`MSG:2003,0,3,"Error 'Scsi error - MEDIUM ERROR:L-EC UNCORRECTABLE ERROR' occurred while reading '/BDMV/STREAM/00011.m2ts' at offset '5642256384'","Error '%1' occurred while reading '%2' at offset '%3'","x","/BDMV/STREAM/00011.m2ts","5642256384"`,
		`MSG:2023,131072,3,"Encountered 77 errors of type 'Read Error' - see http://www.makemkv.com/errors/read/","Encountered %1 errors of type '%2' - see %3","77","Read Error","http://www.makemkv.com/errors/read/"`,
		`MSG:5004,128,2,"0 titles saved, 1 failed","%1 titles saved, %2 failed","0","1"`,
	} {
		o.observe(line)
	}
	err := o.err()
	if err == nil || !strings.Contains(err.Error(), "77 read errors") || !strings.Contains(err.Error(), "00011.m2ts") {
		t.Fatalf("err = %v; want the read errors and the file", err)
	}
	var unreadable *ReadError
	if !errors.As(err, &unreadable) || unreadable.Count != 77 ||
		unreadable.File != "/BDMV/STREAM/00011.m2ts" {
		t.Fatalf("err = %v; want a ReadError of 77 in 00011.m2ts", err)
	}
	var ok ripOutcome
	ok.observe(`MSG:5004,128,2,"1 titles saved, 0 failed","%1 titles saved, %2 failed","1","0"`)
	if ok.err() != nil {
		t.Fatalf("a rip with no failed titles gave %v", ok.err())
	}
}

func TestScannedTitlesComeInTitleOrderWithTheirAudioLanguages(t *testing.T) {
	var lines []string
	for _, id := range []string{"7", "2", "5", "0", "9", "1"} {
		lines = append(lines,
			`TINFO:`+id+`,9,0,"1:30:00"`,
			`SINFO:`+id+`,2,1,6201,"Audio"`, `SINFO:`+id+`,2,3,0,"fra"`,
			`SINFO:`+id+`,1,1,6201,"Audio"`, `SINFO:`+id+`,1,3,0,"eng"`)
	}
	result, err := ParseInfo(strings.Join(lines, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, title := range result.Titles {
		ids = append(ids, title.ID)
		if strings.Join(title.AudioLangs, ",") != "eng,fra" {
			t.Errorf("title %d audio %v; want eng,fra in stream order", title.ID, title.AudioLangs)
		}
	}
	if fmt.Sprint(ids) != "[0 1 2 5 7 9]" {
		t.Fatalf("title order %v; want by ID", ids)
	}
}
