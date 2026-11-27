package encode

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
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

func TestRestartRequeuesRemoteJobs(t *testing.T) {
	dir := t.TempDir()
	q := NewQueue(filepath.Join(dir, "queue.json"))
	q.Add(&QueueItem{ID: "a", Status: StatusQueued})
	q.Claim("w1", "shire", time.Minute)
	q.SaveState()

	reloaded := NewQueue(filepath.Join(dir, "queue.json"))
	if err := reloaded.LoadState(); err != nil {
		t.Fatal(err)
	}
	item, _ := reloaded.Get("a")
	if item.Status != StatusQueued || item.Worker != "" {
		t.Fatalf("after restart = %+v, want queued and unassigned", item)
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
