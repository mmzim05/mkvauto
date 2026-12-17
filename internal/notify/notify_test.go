package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscordPostsAnEmbedWithTheErrorInIt(t *testing.T) {
	var body map[string][]map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := NewDiscordWebhook(srv.URL).SendError("Rip", "read error"); err != nil {
		t.Fatal(err)
	}
	embeds := body["embeds"]
	if len(embeds) != 1 || !strings.Contains(embeds[0]["description"].(string), "read error") {
		t.Fatalf("embeds %v; want one holding the error", embeds)
	}
}

func TestDiscordReportsAnAnswerThatIsNotSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadRequest)
	}))
	defer srv.Close()
	if err := NewDiscordWebhook(srv.URL).SendMessage("hi"); err == nil {
		t.Fatal("a 400 answer was taken as sent")
	}
}

func TestWithoutAnAddressNothingIsSent(t *testing.T) {
	for _, notifier := range []Notifier{NewDiscordWebhook(""), NewNtfy("")} {
		if err := notifier.SendEncodeComplete("Heat", "Blu-ray"); err != nil {
			t.Errorf("%T: %v; want a no-op", notifier, err)
		}
	}
}

func TestNtfySendsTitleAndPriorityHeaders(t *testing.T) {
	var title, priority, message string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title, priority = r.Header.Get("Title"), r.Header.Get("Priority")
		data, _ := io.ReadAll(r.Body)
		message = string(data)
	}))
	defer srv.Close()
	if err := NewNtfy(srv.URL).SendError("Encode", "disk full"); err != nil {
		t.Fatal(err)
	}
	if title != "Error: Encode" || priority != "high" || message != "disk full" {
		t.Fatalf("title %q, priority %q, message %q", title, priority, message)
	}
}

type recorder struct{ calls []string }

func (r *recorder) SendRipComplete(string, int, string) error {
	r.calls = append(r.calls, "rip")
	return nil
}
func (r *recorder) SendEncodeComplete(string, string) error {
	r.calls = append(r.calls, "encode")
	return nil
}
func (r *recorder) SendError(string, string) error { r.calls = append(r.calls, "error"); return nil }

func TestMultiSendsToEveryBackend(t *testing.T) {
	first, second := &recorder{}, &recorder{}
	if err := NewMulti(first, second).SendEncodeComplete("Heat", "DVD"); err != nil {
		t.Fatal(err)
	}
	if len(first.calls) != 1 || len(second.calls) != 1 {
		t.Fatalf("calls %v and %v; want one each", first.calls, second.calls)
	}
}
