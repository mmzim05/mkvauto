package encode

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/profile"
)

func leaseQueue(t *testing.T, ids ...string) *Queue {
	t.Helper()
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	for _, id := range ids {
		q.Add(&QueueItem{ID: id, SourcePath: "/rips/" + id + ".mkv", Status: StatusQueued})
	}
	return q
}

func TestClaimHandsEachJobOutOnce(t *testing.T) {
	q := leaseQueue(t, "a", "b")
	first := q.Claim("w1", "shire", time.Minute)
	second := q.Claim("w2", "rohan", time.Minute)
	if first == nil || second == nil || first.ID == second.ID {
		t.Fatalf("claims = %v, %v; want two different jobs", first, second)
	}
	if q.Claim("w3", "gondor", time.Minute) != nil {
		t.Fatal("third claim got a job from a queue of two")
	}
	if q.GetNext() != nil {
		t.Fatal("local encoder got a job a worker holds")
	}
	if q.GetCurrent() != nil {
		t.Fatal("a remote job counts as the local current job")
	}
}

func TestExpiredLeaseReturnsJob(t *testing.T) {
	q := leaseQueue(t, "a")
	q.Claim("w1", "shire", time.Minute)
	if got := q.ReapExpired(time.Now()); len(got) != 0 {
		t.Fatalf("reaped a live lease: %v", got)
	}
	got := q.ReapExpired(time.Now().Add(2 * time.Minute))
	if len(got) != 1 || got[0].WorkerName != "shire" {
		t.Fatalf("reaped %v, want job a from shire", got)
	}
	item, _ := q.Get("a")
	if item.Status != StatusQueued || item.Worker != "" || item.LeaseUntil != nil {
		t.Fatalf("reaped job = %+v, want queued and unassigned", item)
	}
	if err := q.Heartbeat("a", "w1", "encoding", 50, time.Minute); !errors.Is(err, ErrNotYours) {
		t.Fatalf("heartbeat after reap: %v, want ErrNotYours", err)
	}
	if err := q.FinishRemote("a", "w1", nil); !errors.Is(err, ErrNotYours) {
		t.Fatalf("finish after reap: %v, want ErrNotYours", err)
	}
}

func TestHeartbeatExtendsLease(t *testing.T) {
	q := leaseQueue(t, "a")
	q.Claim("w1", "shire", time.Minute)
	if err := q.Heartbeat("a", "w1", "encoding", 42, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := q.ReapExpired(time.Now().Add(5 * time.Minute)); len(got) != 0 {
		t.Fatal("heartbeat did not extend the lease")
	}
	if item, _ := q.Get("a"); item.Progress != 42 {
		t.Fatalf("progress = %v, want 42", item.Progress)
	}
	if err := q.Heartbeat("a", "w2", "encoding", 50, time.Minute); !errors.Is(err, ErrNotYours) {
		t.Fatal("another worker could heartbeat the job")
	}
}

// A restart keeps remote workers' jobs, with time for their heartbeats to
// come back, and starts this machine's detection over.
func TestRestartKeepsRemoteJobs(t *testing.T) {
	dir := t.TempDir()
	q := NewQueue(filepath.Join(dir, "queue.json"))
	q.Add(&QueueItem{ID: "a", Status: StatusQueued})
	q.Add(&QueueItem{ID: "b", Status: StatusQueued, Analyzing: true})
	q.Add(&QueueItem{ID: "c", Status: StatusQueued})
	q.Claim("w1", "shire", time.Minute)
	q.ClaimAnalysis(LocalWorker, "this machine", 0)
	q.GetNext() // a local encode left with no running HandBrake
	q.SaveState()

	reloaded := NewQueue(filepath.Join(dir, "queue.json"))
	if err := reloaded.LoadState(); err != nil {
		t.Fatal(err)
	}
	remote, _ := reloaded.Get("a")
	if remote.Status != StatusEncoding || remote.Worker != "w1" ||
		remote.LeaseUntil == nil || time.Until(*remote.LeaseUntil) < RestartGrace-time.Minute {
		t.Fatalf("remote job after restart = %+v, want kept with a fresh lease", remote)
	}
	if err := reloaded.Heartbeat("a", "w1", "encoding", 50, time.Minute); err != nil {
		t.Fatalf("the worker's heartbeat after a restart: %v", err)
	}
	detect, _ := reloaded.Get("b")
	if detect.Worker != "" || !detect.Analyzing {
		t.Fatalf("local detection after restart = %+v, want waiting to start over", detect)
	}
	local, _ := reloaded.Get("c")
	if local.Status != StatusQueued {
		t.Fatalf("local encode with nothing running = %+v, want queued", local)
	}
}

func TestHasActiveSourceIgnoresFinishedJobs(t *testing.T) {
	q := leaseQueue(t, "a")
	if !q.HasActiveSource("/rips/a.mkv") {
		t.Fatal("queued job not active")
	}
	q.Complete("a")
	if q.HasActiveSource("/rips/a.mkv") {
		t.Fatal("finished job blocks queuing the movie again")
	}
}

func TestDetectionIsClaimedOnceAndHeld(t *testing.T) {
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "a", Status: StatusQueued, Analyzing: true})
	if q.GetNext() != nil {
		t.Fatal("an item without settings was handed to an encoder")
	}
	got := q.ClaimAnalysis("w1", "shire", time.Minute)
	if got == nil || got.ID != "a" || got.Stage != "downloading" {
		t.Fatalf("claim = %+v", got)
	}
	if q.ClaimAnalysis("local", "gandalf", 0) != nil {
		t.Fatal("one movie detected twice")
	}
	if err := q.SetProfile("a", "w2", &profile.Settings{Class: "HD"}); !errors.Is(err, ErrNotYours) {
		t.Fatalf("another worker stored settings: %v", err)
	}
	if err := q.SetProfile("a", "w1", &profile.Settings{Class: "HD"}); err != nil {
		t.Fatal(err)
	}
	item, _ := q.Get("a")
	if item.Analyzing || item.Worker != "" || item.PresetLabel != "HD" {
		t.Fatalf("after settings: %+v", item)
	}
	if q.ClaimItem("a", "w1", "shire", time.Minute) == nil {
		t.Fatal("the detecting worker could not encode the movie next")
	}
}

func TestExpiredDetectionLeaseReturnsMovie(t *testing.T) {
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "a", Status: StatusQueued, Analyzing: true})
	q.ClaimAnalysis("w1", "shire", time.Minute)
	if reaped := q.ReapExpired(time.Now().Add(2 * time.Minute)); len(reaped) != 1 {
		t.Fatalf("reaped %d", len(reaped))
	}
	if q.ClaimAnalysis("w2", "rohan", time.Minute) == nil {
		t.Fatal("the movie did not go back to the queue")
	}
}

func TestHeldItemIsNotProcessed(t *testing.T) {
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "detect", Status: StatusQueued, Analyzing: true})
	q.Add(&QueueItem{ID: "encode", Status: StatusQueued})
	for _, id := range []string{"detect", "encode"} {
		if err := q.SetHeld(id, true); err != nil {
			t.Fatal(err)
		}
	}
	if q.ClaimAnalysis("w1", "shire", time.Minute) != nil || q.GetNext() != nil {
		t.Fatal("a held movie was handed to a worker")
	}
	if err := q.SetHeld("encode", false); err != nil {
		t.Fatal(err)
	}
	got := q.GetNext()
	if got == nil || got.ID != "encode" {
		t.Fatalf("released movie not encoded: %+v", got)
	}
	if err := q.SetHeld("encode", true); err == nil {
		t.Fatal("a movie being encoded was held")
	}
}

func TestMoveSetsClaimOrder(t *testing.T) {
	q := leaseQueue(t, "a", "b", "c")
	if err := q.Move("c", "a"); err != nil {
		t.Fatal(err)
	}
	if err := q.Move("a", ""); err != nil {
		t.Fatal(err)
	}
	var order []string
	for item := q.Claim("w", "shire", time.Minute); item != nil; item = q.Claim("w", "shire", time.Minute) {
		order = append(order, item.ID)
	}
	if got := strings.Join(order, ""); got != "cba" {
		t.Fatalf("claim order = %s, want cba", got)
	}
}

func TestMoveRefusesClaimedItem(t *testing.T) {
	q := leaseQueue(t, "a", "b")
	q.Claim("w", "shire", time.Minute)
	if err := q.Move("a", ""); err == nil {
		t.Fatal("moved an item a worker holds")
	}
}

func TestRetryRequeuesFailedItem(t *testing.T) {
	q := leaseQueue(t, "a")
	q.Claim("", "", 0)
	if err := q.Retry("a"); err == nil {
		t.Fatal("retried an item that is encoding")
	}
	q.Fail("a", errors.New("cancelled by user"))
	if err := q.Retry("a"); err != nil {
		t.Fatal(err)
	}
	item := q.Claim("", "", 0)
	if item == nil || item.ID != "a" || item.Error != "" {
		t.Fatalf("claim after retry = %+v, want a, no error", item)
	}
}

func TestStopRequeuesHeld(t *testing.T) {
	q := leaseQueue(t, "a", "b")
	q.Claim("w", "shire", time.Minute)
	if err := q.Stop("a"); err != nil {
		t.Fatal(err)
	}
	if err := q.Heartbeat("a", "w", "encoding", 50, time.Minute); !errors.Is(err, ErrNotYours) {
		t.Fatalf("heartbeat after stop = %v, want ErrNotYours", err)
	}
	if item := q.Claim("w", "shire", time.Minute); item == nil || item.ID != "b" {
		t.Fatalf("claim after stop = %+v, want b (a is held)", item)
	}
	if err := q.Stop("a"); err == nil {
		t.Fatal("stopped an item that is not running")
	}
}

func TestATunedItemIsNeverHandedToARemoteWorker(t *testing.T) {
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "t", SourcePath: "/rips/t.mkv", Status: StatusQueued, Tuned: true})
	if q.Claim("w1", "rohan", time.Minute) != nil {
		t.Fatal("a remote worker got a tuned item")
	}
	if got := q.GetNext(); got == nil || got.ID != "t" {
		t.Fatalf("this machine did not get the tuned item: %v", got)
	}
}
