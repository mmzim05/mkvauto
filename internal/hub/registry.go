package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
)

const (
	// Lease is how long a worker holds a job without a heartbeat.
	Lease          = 2 * time.Minute
	joinCodeTTL    = 15 * time.Minute
	maxUploadChunk = 64 << 20
	reapInterval   = 20 * time.Second

	// LocalID is this machine's own encoder in the worker list. Its record
	// has no token, so no worker can sign in as it.
	LocalID = encode.LocalWorker
)

// Worker is a joined worker. Only a hash of its token is stored.
type Worker struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"token_hash"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	// Chosen in the window. Threads (the core limit) is sent with each
	// job, so cores are managed from the main server; 0 means "the worker's
	// own default". A paused worker freezes its running encode and takes no
	// new job until resumed.
	Color   string `json:"color,omitempty"`
	Threads int    `json:"threads,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
	// Manual turns auto encode off: the worker finishes its job but takes
	// no new one by itself. Stored inverted so existing workers stay on.
	Manual bool `json:"manual,omitempty"`
	// Foreground turns adaptive priority off: its encodes and detections
	// run at normal priority. Stored inverted so workers are adaptive.
	Foreground bool `json:"foreground,omitempty"`
	// Cores is how many CPU cores the worker's machine has, as it reported.
	Cores int `json:"cores,omitempty"`
	// EncodeFirst makes the worker encode queued movies before it detects
	// the settings of others; by default detection comes first.
	EncodeFirst bool `json:"encode_first,omitempty"`
	// Version is the mkvauto version the worker runs, as it reported.
	// UpdateTo is the version it was asked to update to (Update),
	// UpdateError why its last update failed.
	Version     string `json:"version,omitempty"`
	UpdateTo    string `json:"update_to,omitempty"`
	UpdateError string `json:"update_error,omitempty"`
}

// maxStatsHeader bounds the stats a worker sends with a request.
const maxStatsHeader = 8 << 10

// noteStats keeps the stats a worker sent with a claim or heartbeat
// (X-Mkvauto-Stats, JSON). A missing or unreadable header changes nothing.
func (c *registry) noteStats(r *http.Request, worker *Worker) {
	raw := r.Header.Get("X-Mkvauto-Stats")
	if raw == "" || len(raw) > maxStatsHeader {
		return
	}
	var stats sysstats.Stats
	if json.Unmarshal([]byte(raw), &stats) != nil {
		return
	}
	c.mu.Lock()
	c.stats[worker.ID] = &stats
	c.mu.Unlock()
}

// statsOf is what worker id last reported, nil if nothing.
func (c *registry) statsOf(id string) *sysstats.Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats[id]
}

// noteUpdate keeps the step a worker's update is at.
func (c *registry) noteUpdate(id string, p update.Progress) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates[id] = p
}

// updateOf is how far worker id's update is; ok is false when it reported
// none.
func (c *registry) updateOf(id string) (p update.Progress, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok = c.updates[id]
	return p, ok
}

// clearUpdate forgets the step: a worker that claims is not updating.
func (c *registry) clearUpdate(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.updates, id)
}

// workerColors are the default outline colours, one per worker in turn.
var workerColors = []string{"#4fc3f7", "#81c784", "#ffb74d", "#ba68c8",
	"#f06292", "#ffd54f", "#4db6ac", "#a1887f"}

var (
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// registry keeps the joined workers and open join codes.
type registry struct {
	mu      sync.Mutex
	path    string
	workers []*Worker
	codes   map[string]time.Time
	// uploadMu serializes writes to one job's upload file.
	uploadMu sync.Map
	// stats is how busy each remote worker's machine is, as it last
	// reported (X-Mkvauto-Stats). Kept in memory only: it changes every
	// few seconds and means nothing after a restart.
	stats map[string]*sysstats.Stats
	// updates is how far each updating worker is (POST /worker/update);
	// memory only, and dropped at the worker's next claim.
	updates map[string]update.Progress
}

func newRegistry(path string) *registry {
	return &registry{path: path, codes: map[string]time.Time{},
		stats: map[string]*sysstats.Stats{}, updates: map[string]update.Progress{}}
}

func (c *registry) load() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.addLocal() // also when the file is missing or unreadable
	data, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &c.workers); err != nil {
		return err
	}
	// Workers joined before colours existed get one now.
	for i, w := range c.workers {
		if w.Color == "" {
			w.Color = workerColors[i%len(workerColors)]
		}
	}
	return nil
}

// addLocal puts this machine's own encoder first in the list, so it can be
// named and coloured like any worker. The caller holds c.mu.
func (c *registry) addLocal() {
	for _, w := range c.workers {
		if w.ID == LocalID {
			return
		}
	}
	name, err := os.Hostname()
	if err != nil {
		name = "this machine"
	}
	local := &Worker{ID: LocalID, Name: cleanWorkerName(name),
		CreatedAt: time.Now(), Color: workerColors[0]}
	c.workers = append([]*Worker{local}, c.workers...)
}

// save writes the worker list. The caller holds c.mu.
func (c *registry) save() error {
	data, err := json.MarshalIndent(c.workers, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newJoinCode returns a one-time code that is valid for joinCodeTTL.
func (c *registry) newJoinCode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for code, expires := range c.codes {
		if now.After(expires) {
			delete(c.codes, code)
		}
	}
	code := randomString(7)[:10]
	c.codes[code] = now.Add(joinCodeTTL)
	return code
}

// join trades a join code for a new worker and its token.
func (c *registry) join(code, name string) (*Worker, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	code = strings.ToUpper(strings.TrimSpace(code))
	expires, ok := c.codes[code]
	if !ok || time.Now().After(expires) {
		return nil, "", errors.New("join code is wrong or expired")
	}
	delete(c.codes, code)
	token := randomString(32)
	record := &Worker{
		ID:        uuid.New().String(),
		Name:      cleanWorkerName(name),
		TokenHash: hashToken(token),
		CreatedAt: time.Now(),
		LastSeen:  time.Now(),
		Color:     workerColors[len(c.workers)%len(workerColors)],
	}
	c.workers = append(c.workers, record)
	if err := c.save(); err != nil {
		return nil, "", err
	}
	return record, token, nil
}

func cleanWorkerName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.TrimSpace(name))
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = "worker"
	}
	return name
}

// authenticate returns the worker a bearer token belongs to.
func (c *registry) authenticate(r *http.Request) *Worker {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return nil
	}
	hash := hashToken(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.workers {
		if w.TokenHash == "" {
			continue // the local encoder never signs in
		}
		if subtle.ConstantTimeCompare([]byte(w.TokenHash), []byte(hash)) == 1 {
			if time.Since(w.LastSeen) > 10*time.Second {
				w.LastSeen = time.Now()
				c.save()
			}
			copied := *w
			return &copied
		}
	}
	return nil
}

// update changes one worker's record and saves the list.
func (c *registry) update(id string, change func(*Worker)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.workers {
		if w.ID == id {
			change(w)
			return c.save()
		}
	}
	return fmt.Errorf("no worker %s", id)
}

func (c *registry) revoke(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.stats, id)
	kept := c.workers[:0]
	found := false
	for _, w := range c.workers {
		if w.ID == id {
			found = true
			continue
		}
		kept = append(kept, w)
	}
	if !found {
		return fmt.Errorf("no worker %s", id)
	}
	c.workers = kept
	return c.save()
}

func (c *registry) list() []Worker {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Worker, len(c.workers))
	for i, w := range c.workers {
		out[i] = *w
	}
	return out
}

func (c *registry) lockUpload(id string) func() {
	mu, _ := c.uploadMu.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}
