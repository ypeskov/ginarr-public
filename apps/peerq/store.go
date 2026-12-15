package main

// The store is the single writer of the exchange history. Every change is one
// JSON line appended to events.jsonl and fsynced before the caller hears
// "accepted". Everything else (in-memory state, state.json, the per-message
// Markdown files) is a view rebuilt from that log on start.

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Event types in events.jsonl.
const (
	evMessage  = "message"
	evClose    = "close"
	evClaim    = "claim"
	evJobState = "job_state"
	evRetry    = "retry"
	evRelease  = "release"  // a run's agent has exited; its thread is free again
	evCooldown = "cooldown" // no starts for a worker until Until (rate limit)
	evHold     = "hold"     // no starts for a worker until it says hello (Reason empty: cleared)
	evUpload   = "upload"   // From stored the blob in Attachments[0]; may reference it in a message
)

// Failure classes a worker reports with finish (roadmap peerq-v2, stage B).
const (
	classTerminal  = "terminal"   // bad model, effort or config, access denied: no retries
	classAuth      = "auth"       // the worker's login is broken: hold its starts
	classRateLimit = "rate_limit" // shared cooldown, the attempt is refunded
	classTransient = "transient"  // network or server trouble: retry after a backoff
	classTimeout   = "timeout"    // the agent ran out of time
	classNoReply   = "no_reply"   // the agent exited cleanly without replying
	classResume    = "resume"     // resuming the session failed: start a fresh one
)

type Event struct {
	N    int64     `json:"n"`
	TS   time.Time `json:"ts"`
	Type string    `json:"type"`

	// message
	Thread    string `json:"thread,omitempty"`
	Seq       int    `json:"seq,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Body      string `json:"body,omitempty"`
	InReplyTo int    `json:"in_reply_to,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	ReqHash   string `json:"req_hash,omitempty"`
	Model     string `json:"model,omitempty"`    // for the worker that answers; empty: its default
	Effort    string `json:"effort,omitempty"`   // reasoning effort, likewise
	Priority  string `json:"priority,omitempty"` // "high" or empty (normal)
	// Files of the message; their bytes are in <data>/blobs/<sha256>, written
	// and fsynced before this event.
	Attachments []Attachment `json:"attachments,omitempty"`

	// close: Thread, From
	// claim / job_state
	Job        string    `json:"job,omitempty"`
	Worker     string    `json:"worker,omitempty"`
	Attempt    int       `json:"attempt,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	State      string    `json:"state,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Run        string    `json:"run,omitempty"`       // claim, job_state, release: one hand-out
	Home       string    `json:"home,omitempty"`      // claim: the worker's CODEX_HOME id; binds the thread
	NotBefore  time.Time `json:"not_before,omitzero"` // job_state: backoff before the next attempt
	Refund     bool      `json:"refund,omitempty"`    // job_state: the attempt does not count
	Until      time.Time `json:"until,omitzero"`      // cooldown
	// job_state may carry the worker restriction its outcome causes, so the
	// outcome and the restriction land in one fsynced line.
	Hold           string    `json:"hold,omitempty"`
	CooldownUntil  time.Time `json:"cooldown_until,omitzero"`
	CooldownReason string    `json:"cooldown_reason,omitempty"`
	// hold with Clear: exactly these hold keys are lifted (a hello scoped to
	// one executor). Without it, a hold event lifts every hold of the worker.
	Clear []string `json:"clear,omitempty"`
}

// Attachment is a file of a message: metadata in the journal, the bytes
// content-addressed under <data>/blobs.
type Attachment struct {
	Name   string `json:"name"`
	Mime   string `json:"mime"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Message struct {
	Thread    string    `json:"thread"`
	Seq       int       `json:"seq"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Kind      string    `json:"kind,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	InReplyTo int       `json:"in_reply_to,omitempty"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Priority  string    `json:"priority,omitempty"`
	Created   time.Time `json:"created"`
	Body      string    `json:"body"`
	// Attachments: metadata only; GET /api/blob serves the bytes.
	Attachments []Attachment `json:"attachments,omitempty"`
	n           int64        // the event's ordinal in events.jsonl: the feed cursor
}

type Thread struct {
	ID       string     `json:"id"`
	Subject  string     `json:"subject"`
	Kind     string     `json:"kind"`
	Author   string     `json:"author"`
	Peer     string     `json:"peer"`
	Created  time.Time  `json:"created"`
	Status   string     `json:"status"` // open | answered | closed
	Messages []*Message `json:"-"`
}

// Job states.
const (
	jobPending   = "pending"
	jobRunning   = "running"
	jobSucceeded = "succeeded"
	jobFailed    = "failed"
)

// A Job exists for every message addressed to a participant that has a
// worker. It is done when that participant replies to the message.
type Job struct {
	ID       string `json:"id"` // <thread>#<seq>
	Thread   string `json:"thread"`
	Seq      int    `json:"seq"`
	Worker   string `json:"worker"`
	Kind     string `json:"kind,omitempty"`     // the thread's: routes the job to an executor
	Model    string `json:"model,omitempty"`    // asked for by the sender; empty: worker default
	Effort   string `json:"effort,omitempty"`   // likewise
	Priority string `json:"priority,omitempty"` // "high" or empty (normal)
	State    string `json:"state"`
	Attempt  int    `json:"attempt"`
	// Run is the hand-out whose agent may still be running, even after its
	// reply settled the job. Its thread gets no new hand-out until the worker
	// releases the run or LeaseUntil passes.
	Run        string    `json:"run,omitempty"`
	Home       string    `json:"home,omitempty"` // of the latest run; the thread is bound to it
	Started    time.Time `json:"started,omitzero"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	NotBefore  time.Time `json:"not_before,omitzero"`
	Reason     string    `json:"reason,omitempty"`
	Enqueued   time.Time `json:"enqueued"`
	Updated    time.Time `json:"updated"`
}

// priorityAging: a normal job that has waited this long ranks with high
// ones, so a stream of high jobs cannot starve it. No pre-emption: a high
// job waits for a free slot like any other.
const priorityAging = 15 * time.Minute

func (j *Job) rank(now time.Time) int {
	if j.Priority == "high" || now.Sub(j.Enqueued) >= priorityAging {
		return 0
	}
	return 1
}

// active reports whether the job's run may still be executing.
// A running job without a run id is a v1 claim: its lease still protects it.
func (j *Job) active(now time.Time) bool {
	return (j.Run != "" || j.State == jobRunning) && now.Before(j.LeaseUntil)
}

type cooldown struct {
	Until  time.Time
	Reason string
}

type Limits struct {
	MaxMessagesPerThread int           `json:"max_messages_per_thread"`
	MaxNewThreadsPerDay  int           `json:"max_new_threads_per_day"`
	MaxBodyBytes         int           `json:"max_body_bytes"`
	MaxAttempts          int           `json:"max_attempts"`
	Lease                time.Duration `json:"lease"`
	DayZone              string        `json:"day_zone"`
	// Hand-outs per worker in any 60 minutes, retries included (proposed by
	// Ginarr, not an OpenAI quota). 0 turns the window off.
	MaxStartsPerHour int `json:"max_starts_per_hour"`
	// Files per worker answer, files per ask or reply (reference images),
	// and bytes per file (images, set by Ginarr).
	MaxAttachments        int   `json:"max_attachments"`
	MaxRequestAttachments int   `json:"max_request_attachments"`
	MaxAttachmentBytes    int64 `json:"max_attachment_bytes"`
}

// Proposed by Ginarr.
func defaultLimits() Limits {
	return Limits{
		MaxMessagesPerThread:  12, // six rounds of ask/reply
		MaxNewThreadsPerDay:   40,
		MaxBodyBytes:          64 << 10,
		MaxAttempts:           3,
		Lease:                 25 * time.Minute,
		DayZone:               "Europe/Berlin",
		MaxStartsPerHour:      30,
		MaxAttachments:        1,
		MaxRequestAttachments: 4,
		MaxAttachmentBytes:    10 << 20,
	}
}

// Policy restricts what one participant may do (serve.json participants).
// It comes from the configuration, keyed by the token's identity; nothing a
// client sends can widen it. Empty fields restrict nothing.
type Policy struct {
	Kinds               []string // kinds it may open threads with and reply in
	AskTo               []string // participants it may open threads to
	MaxNewThreadsPerDay int      // overrides limits.max_new_threads_per_day for it
}

// restricted: a participant with a kind or recipient list sees only its own
// threads' jobs in status and cannot requeue failed jobs.
func (p Policy) restricted() bool { return len(p.Kinds) > 0 || len(p.AskTo) > 0 }

type idemKey struct{ who, id string }

type idemVal struct {
	hash   string
	thread string
	seq    int
}

type Store struct {
	dir     string
	workers map[string]bool // participants that get jobs
	limits  Limits
	zone    *time.Location
	now     func() time.Time

	mu      sync.Mutex
	lock    *os.File // flock held for the Store's lifetime: one writer per data dir
	log     *os.File
	size    int64 // bytes of events.jsonl that end in a complete line
	n       int64
	threads map[string]*Thread
	jobs    map[string]*Job
	idem    map[idemKey]idemVal
	starts  map[string][]time.Time // claim times per worker, last hour, oldest first
	cool    map[string]cooldown
	hold    map[string]string // holdKey(worker, home) -> why that home's starts are held
	// bound: thread -> the home whose Codex sessions hold it (stage C′). An
	// entry with "" is a thread claimed before homes existed.
	bound map[string]string
	// info: from hello and claims, not journalled, keyed by executorKey: a
	// worker with a kinds list (the image executor) has its own entry.
	info    map[string]WorkerInfo
	changed chan struct{} // closed and replaced on every event
	feed    []*Message    // every message in journal order, so ascending n
	policy  map[string]Policy
	// kindHomes: homes that claimed a job of a restricted kind (image). A
	// plain hello leaves their holds alone; they belong to that executor.
	kindHomes map[string]bool
	// uploads: sha256 -> the blob's metadata and who uploaded it, from upload
	// events; an uploader may reference its blob in ask and reply.
	uploads map[string]*upload
	blobs   blobState
	// paused: the claim gate (POST /api/pause), in memory only: a server
	// restart opens it again. While set, no job is handed out. Each change
	// replaces the value and status copies it, so no snapshot shares it.
	paused *Pause
}

// Pause closes the claim gate, so an installer can let running jobs finish
// without new ones starting.
type Pause struct {
	Since  time.Time `json:"since"`
	Reason string    `json:"reason,omitempty"`
}

type upload struct {
	meta Attachment
	by   map[string]bool
}

var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("forbidden")
	ErrLimit     = errors.New("limit reached")
	ErrConflict  = errors.New("conflict")
	ErrInvalid   = errors.New("invalid request")
)

func OpenStore(dir string, workers []string, limits Limits) (*Store, error) {
	zone, err := time.LoadLocation(limits.DayZone)
	if err != nil {
		return nil, fmt.Errorf("day zone: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		dir: dir, limits: limits, zone: zone, now: time.Now,
		workers: map[string]bool{},
		threads: map[string]*Thread{},
		jobs:    map[string]*Job{},
		idem:    map[idemKey]idemVal{},
		starts:  map[string][]time.Time{},
		cool:    map[string]cooldown{},
		hold:    map[string]string{},
		info:    map[string]WorkerInfo{},
		bound:   map[string]string{},
		changed: make(chan struct{}),
		policy:  map[string]Policy{},

		kindHomes: map[string]bool{},
		uploads:   map[string]*upload{},
		blobs:     blobState{durable: map[string]bool{}},
	}
	for _, w := range workers {
		s.workers[w] = true
	}
	lock, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	s.lock = lock
	path := filepath.Join(dir, "events.jsonl")
	if err := s.replay(path); err != nil {
		lock.Close()
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		lock.Close()
		return nil, err
	}
	s.log = f
	if err := s.renderAll(); err != nil {
		s.Close()
		return nil, err
	}
	s.checkBlobs()
	return s, nil
}

// SetPolicy sets one participant's restrictions; serve() calls it from
// serve.json before serving.
func (s *Store) SetPolicy(name string, p Policy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy[name] = p
}

// Restricted reports whether name has a kind or recipient restriction.
func (s *Store) Restricted(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy[name].restricted()
}

// checkBlobs reports, loudly, every attachment whose bytes are missing or
// have the wrong size. It never stops the server: the messages stay readable,
// only those files cannot be fetched.
func (s *Store) checkBlobs() {
	for _, m := range s.feed {
		for _, a := range m.Attachments {
			fi, err := os.Stat(s.blobPath(a.SHA256))
			switch {
			case err != nil:
				fmt.Fprintf(os.Stderr, "peerq: ERROR: blob %s of %s#%d is missing: %v\n", a.SHA256, m.Thread, m.Seq, err)
			case fi.Size() != a.Size:
				fmt.Fprintf(os.Stderr, "peerq: ERROR: blob %s of %s#%d has %d bytes, the journal says %d\n",
					a.SHA256, m.Thread, m.Seq, fi.Size(), a.Size)
			}
		}
	}
}

// lockDir takes an exclusive, non-blocking flock on <dir>/lock, so a second
// server on the same data dir fails instead of writing a diverging history.
func lockDir(dir string) (*os.File, error) { return lockFile(filepath.Join(dir, "lock")) }

// lockFile takes an exclusive, non-blocking flock on path.
func lockFile(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s is in use by another peerq process", dir)
		}
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	return f, nil
}

func (s *Store) Close() error {
	err := s.log.Close()
	s.lock.Close() // releases the flock
	return err
}

// replay folds events.jsonl into memory. An event is acknowledged only after
// its line, newline included, is fsynced, so bytes after the last newline are
// a torn write that was never acknowledged: they are cut off before anything
// is applied, even when they happen to parse as JSON. Otherwise the next
// append would glue a new event onto them. Any complete line that does not
// parse is real damage and stops the server.
func (s *Store) replay(path string) error {
	if err := s.cutTornTail(path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return fmt.Errorf("%s line %d: %w", path, line, err)
		}
		s.apply(&e)
	}
	return sc.Err()
}

// cutTornTail truncates path after its last newline and records the size.
func (s *Store) cutTornTail(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	keep := bytes.LastIndexByte(b, '\n') + 1
	if keep < len(b) {
		fmt.Fprintf(os.Stderr, "peerq: dropping %d unterminated bytes at the end of %s\n", len(b)-keep, path)
		if err := os.Truncate(path, int64(keep)); err != nil {
			return err
		}
	}
	s.size = int64(keep)
	return nil
}

// apply folds one event into memory. It never fails: validation happens
// before an event is written.
func (s *Store) apply(e *Event) {
	s.n = max(s.n, e.N)
	switch e.Type {
	case evMessage:
		t := s.threads[e.Thread]
		if t == nil {
			t = &Thread{ID: e.Thread, Subject: e.Subject, Kind: e.Kind,
				Author: e.From, Peer: e.To, Created: e.TS, Status: "open"}
			s.threads[e.Thread] = t
		}
		m := &Message{Thread: e.Thread, Seq: e.Seq, From: e.From, To: e.To, Kind: e.Kind,
			Subject: e.Subject, InReplyTo: e.InReplyTo, Model: e.Model, Effort: e.Effort, Priority: e.Priority,
			Created: e.TS, Body: e.Body, Attachments: e.Attachments, n: e.N}
		t.Messages = append(t.Messages, m)
		s.feed = append(s.feed, m)
		if e.From != t.Author {
			t.Status = "answered"
		} else if t.Status != "closed" {
			t.Status = "open"
		}
		if e.RequestID != "" {
			s.idem[idemKey{e.From, e.RequestID}] = idemVal{e.ReqHash, e.Thread, e.Seq}
		}
		// A worker gets jobs only in threads it did not open: in its own
		// thread the messages to it are answers for its author's chat, and a
		// second agent answering them would compete with that chat. The
		// author is fixed by the thread's first event, so replay agrees.
		if s.workers[e.To] && e.To != t.Author {
			id := jobID(e.Thread, e.Seq)
			s.jobs[id] = &Job{ID: id, Thread: e.Thread, Seq: e.Seq, Worker: e.To, Kind: t.Kind, Model: e.Model, Effort: e.Effort,
				Priority: e.Priority, State: jobPending, Enqueued: e.TS, Updated: e.TS}
		}
		// A reply settles the job of the message it answers. The run keeps
		// its lease: the agent is still finishing its turn.
		if e.InReplyTo > 0 {
			if j := s.jobs[jobID(e.Thread, e.InReplyTo)]; j != nil && j.Worker == e.From {
				j.State, j.Reason, j.NotBefore, j.Updated = jobSucceeded, "", time.Time{}, e.TS
				if j.Run == "" { // events from before run ids
					j.LeaseUntil = time.Time{}
				}
			}
		}
	case evClose:
		if t := s.threads[e.Thread]; t != nil {
			t.Status = "closed"
		}
		for _, j := range s.jobs {
			if j.Thread == e.Thread && (j.State == jobPending || j.State == jobRunning) {
				j.State, j.Reason, j.Updated = jobFailed, "thread closed", e.TS
			}
		}
	case evClaim:
		if j := s.jobs[e.Job]; j != nil {
			j.State, j.Attempt, j.Run, j.Home, j.Started, j.LeaseUntil, j.NotBefore, j.Updated =
				jobRunning, e.Attempt, e.Run, e.Home, e.TS, e.LeaseUntil, time.Time{}, e.TS
			// A restricted kind runs a fresh session every time, so its thread
			// is never bound to a home; its home is remembered as that
			// executor's for hello.
			if restrictedKinds[j.Kind] {
				s.kindHomes[e.Home] = true
			} else if b, ok := s.bound[j.Thread]; !ok || b == "" {
				s.bound[j.Thread] = e.Home
			}
		}
		s.starts[e.Worker] = append(s.starts[e.Worker], e.TS)
	case evRetry:
		// The run, if any, keeps its lease: retry never doubles an execution.
		if j := s.jobs[e.Job]; j != nil {
			j.State, j.Attempt, j.Reason, j.NotBefore, j.Updated = jobPending, 0, "manual retry", time.Time{}, e.TS
		}
	case evJobState:
		if j := s.jobs[e.Job]; j != nil {
			j.State, j.Reason, j.NotBefore, j.Updated = e.State, e.Reason, e.NotBefore, e.TS
			if e.Refund {
				j.Attempt = max(0, j.Attempt-1)
			}
			if e.State != jobRunning && e.Run == j.Run { // the worker reports after the agent exited
				j.Run, j.LeaseUntil = "", time.Time{}
			}
			if e.Hold != "" {
				s.hold[holdKey(j.Worker, j.Home)] = e.Hold
			}
			if !e.CooldownUntil.IsZero() {
				s.cool[j.Worker] = cooldown{e.CooldownUntil, e.CooldownReason}
			}
		}
	case evRelease:
		if j := s.jobs[e.Job]; j != nil && j.Run == e.Run {
			j.Run, j.LeaseUntil, j.Updated = "", time.Time{}, e.TS
		}
	case evUpload:
		if len(e.Attachments) == 1 {
			a := e.Attachments[0]
			u := s.uploads[a.SHA256]
			if u == nil {
				u = &upload{meta: a, by: map[string]bool{}}
				s.uploads[a.SHA256] = u
			}
			u.by[e.From] = true
		}
	case evCooldown:
		s.cool[e.Worker] = cooldown{e.Until, e.Reason}
	case evHold: // only clears now: hello lifts the holds of its executor
		if e.Clear != nil {
			for _, k := range e.Clear {
				delete(s.hold, k)
			}
		} else { // before executors: every hold of the worker
			for k := range s.hold {
				if k == e.Worker || strings.HasPrefix(k, e.Worker+"/") {
					delete(s.hold, k)
				}
			}
		}
		if e.Reason != "" {
			s.hold[holdKey(e.Worker, e.Home)] = e.Reason
		}
	}
}

func jobID(thread string, seq int) string { return fmt.Sprintf("%s#%d", thread, seq) }

// append writes, fsyncs, applies and renders one event. Caller holds s.mu.
func (s *Store) append(e *Event) error {
	e.N = s.n + 1
	if e.TS.IsZero() {
		e.TS = s.now().UTC()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line := append(b, '\n')
	if _, err := s.log.Write(line); err != nil {
		s.rollback()
		return err
	}
	if err := s.log.Sync(); err != nil {
		s.rollback()
		return err
	}
	s.size += int64(len(line))
	s.apply(e)
	if e.Type == evMessage {
		if err := s.renderMessage(s.threads[e.Thread], e.Seq); err != nil {
			fmt.Fprintf(os.Stderr, "peerq: render %s#%d: %v\n", e.Thread, e.Seq, err)
		}
	}
	if err := s.writeState(); err != nil {
		fmt.Fprintf(os.Stderr, "peerq: state.json: %v\n", err)
	}
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}

// rollback cuts a failed, unacknowledged write off the log, so the next event
// does not start mid-line. If even that fails, replay drops the tail on start.
func (s *Store) rollback() {
	if err := s.log.Truncate(s.size); err != nil {
		fmt.Fprintf(os.Stderr, "peerq: rollback events.jsonl to %d bytes: %v\n", s.size, err)
	}
}

func hashReq(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func newThreadID(now time.Time, subject string) string {
	slug := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(subject), "-"), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	if slug == "" {
		slug = "thread"
	}
	var r [4]byte
	rand.Read(r[:])
	return fmt.Sprintf("%s-%s-%s", now.Format("2006-01-02"), slug, hex.EncodeToString(r[:]))
}

type AskIn struct {
	From, To, Kind, Subject, Body, RequestID string
	Model, Effort, Priority                  string // optional, for the answering worker
	// Attachments: sha256 of blobs the sender uploaded (reference images).
	Attachments []string
}

// modelRe bounds what reaches Codex's -c model="..." / model_reasoning_effort="...":
// a name, never a quote or a TOML fragment. Codex itself rejects unknown values.
var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

// checkPriority normalises a priority: "normal" is stored as empty.
func checkPriority(p *string) error {
	switch *p {
	case "", "normal":
		*p = ""
	case "high":
	default:
		return fmt.Errorf("%w: priority must be high or normal", ErrInvalid)
	}
	return nil
}

// reqParts adds the priority and attachments to a request hash only when
// set, so request ids sent before they existed keep their hash.
func reqParts(prio string, attach []string, parts ...string) []string {
	if prio != "" {
		parts = append(parts, "priority="+prio)
	}
	if len(attach) > 0 {
		parts = append(parts, "attachments="+strings.Join(attach, ","))
	}
	return parts
}

func checkModel(model, effort string) error {
	if model != "" && !modelRe.MatchString(model) {
		return fmt.Errorf("%w: bad model name %q", ErrInvalid, model)
	}
	if effort != "" && !modelRe.MatchString(effort) {
		return fmt.Errorf("%w: bad effort %q", ErrInvalid, effort)
	}
	return nil
}

// research: an errand (web, facts, reading the vault). image: a drawing,
// answered with an attached file by the image executor.
var kinds = map[string]bool{"review": true, "bug": true, "idea": true, "question": true, "research": true, kindImage: true}

const kindImage = "image"

// restrictedKinds go only to an executor that names them in its claim; a
// claim without a kinds list never gets them, so the regular worker, which
// reads the vault, never runs a drawing request (docs/peerq.md, "Images").
var restrictedKinds = map[string]bool{kindImage: true}

// claimable says whether a claim with this kinds list may take a job of kind.
func claimable(kind string, kinds []string) bool {
	if len(kinds) == 0 {
		return !restrictedKinds[kind]
	}
	return slices.Contains(kinds, kind)
}

func checkKinds(list []string) error {
	for _, k := range list {
		if !kinds[k] {
			return fmt.Errorf("%w: unknown kind %q", ErrInvalid, k)
		}
	}
	return nil
}

// Ask opens a thread. A repeated request_id with the same content returns the
// original result; with different content it is a conflict.
func (s *Store) Ask(in AskIn, participants map[string]bool) (*Message, error) {
	if !participants[in.To] || in.To == in.From {
		return nil, fmt.Errorf("%w: unknown recipient %q", ErrInvalid, in.To)
	}
	if in.Kind == "" {
		in.Kind = "question"
	}
	if !kinds[in.Kind] {
		return nil, fmt.Errorf("%w: kind must be review, bug, idea, question, research or image", ErrInvalid)
	}
	if strings.TrimSpace(in.Subject) == "" || strings.TrimSpace(in.Body) == "" {
		return nil, fmt.Errorf("%w: subject and body are required", ErrInvalid)
	}
	if len(in.Body) > s.limits.MaxBodyBytes {
		return nil, fmt.Errorf("%w: body over %d bytes", ErrLimit, s.limits.MaxBodyBytes)
	}
	if err := checkModel(in.Model, in.Effort); err != nil {
		return nil, err
	}
	if err := checkPriority(&in.Priority); err != nil {
		return nil, err
	}
	if len(in.Attachments) > s.limits.MaxRequestAttachments {
		return nil, fmt.Errorf("%w: %d attachments, at most %d", ErrLimit, len(in.Attachments), s.limits.MaxRequestAttachments)
	}
	h := hashReq(reqParts(in.Priority, in.Attachments, "ask", in.To, in.Kind, in.Subject, in.Body, in.Model, in.Effort)...)
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, err := s.idempotent(in.From, in.RequestID, h); m != nil || err != nil {
		return m, err
	}
	pol := s.policy[in.From]
	if len(pol.Kinds) > 0 && !slices.Contains(pol.Kinds, in.Kind) {
		return nil, fmt.Errorf("%w: %s may open only %s threads", ErrForbidden, in.From, strings.Join(pol.Kinds, ", "))
	}
	if len(pol.AskTo) > 0 && !slices.Contains(pol.AskTo, in.To) {
		return nil, fmt.Errorf("%w: %s may open threads only to %s", ErrForbidden, in.From, strings.Join(pol.AskTo, ", "))
	}
	limit := cmp.Or(pol.MaxNewThreadsPerDay, s.limits.MaxNewThreadsPerDay)
	if n := s.threadsToday(in.From); n >= limit {
		return nil, fmt.Errorf("%w: %d new threads today", ErrLimit, n)
	}
	atts, err := s.references(in.From, nil, in.Attachments)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	// The random suffix makes a clash unlikely; the check makes it impossible.
	// A clash would file a new question under an old thread.
	id := newThreadID(now.In(s.zone), in.Subject)
	for try := 0; s.threads[id] != nil; try++ {
		if try == 8 {
			return nil, fmt.Errorf("%w: no free thread id for %q", ErrConflict, in.Subject)
		}
		id = newThreadID(now.In(s.zone), in.Subject)
	}
	e := &Event{Type: evMessage, TS: now, Thread: id, Seq: 1,
		From: in.From, To: in.To, Kind: in.Kind, Subject: in.Subject, Body: in.Body,
		RequestID: in.RequestID, ReqHash: h, Model: in.Model, Effort: in.Effort, Priority: in.Priority, Attachments: atts}
	if err := s.append(e); err != nil {
		return nil, err
	}
	return s.threads[e.Thread].Messages[0], nil
}

type ReplyIn struct {
	From, Thread, Body, RequestID string
	Model, Effort, Priority       string // optional, for the answering worker
	InReplyTo                     int
	// Attachments: sha256 of blobs the sender uploaded or that are already
	// attached in the thread.
	Attachments []string
}

func (s *Store) Reply(in ReplyIn) (*Message, error) {
	if strings.TrimSpace(in.Body) == "" {
		return nil, fmt.Errorf("%w: body is required", ErrInvalid)
	}
	if len(in.Body) > s.limits.MaxBodyBytes {
		return nil, fmt.Errorf("%w: body over %d bytes", ErrLimit, s.limits.MaxBodyBytes)
	}
	if err := checkModel(in.Model, in.Effort); err != nil {
		return nil, err
	}
	if err := checkPriority(&in.Priority); err != nil {
		return nil, err
	}
	if len(in.Attachments) > s.limits.MaxRequestAttachments {
		return nil, fmt.Errorf("%w: %d attachments, at most %d", ErrLimit, len(in.Attachments), s.limits.MaxRequestAttachments)
	}
	h := hashReq(reqParts(in.Priority, in.Attachments, "reply", in.Thread, fmt.Sprint(in.InReplyTo), in.Body, in.Model, in.Effort)...)
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, err := s.idempotent(in.From, in.RequestID, h); m != nil || err != nil {
		return m, err
	}
	t, err := s.threadFor(in.Thread, in.From)
	if err != nil {
		return nil, err
	}
	if t.Status == "closed" {
		return nil, fmt.Errorf("%w: thread is closed", ErrConflict)
	}
	// An image thread is one request and its answer, which only the image
	// executor posts (Answer): a follow-up would need the drawing's context,
	// and every one would spend an image's worth of quota.
	if t.Kind == kindImage {
		return nil, fmt.Errorf("%w: an image thread takes one request and its answer; ask again in a new thread", ErrConflict)
	}
	if pol := s.policy[in.From]; len(pol.Kinds) > 0 && !slices.Contains(pol.Kinds, t.Kind) {
		return nil, fmt.Errorf("%w: %s may reply only in %s threads", ErrForbidden, in.From, strings.Join(pol.Kinds, ", "))
	}
	if len(t.Messages) >= s.limits.MaxMessagesPerThread {
		return nil, fmt.Errorf("%w: %d messages in thread; the owner decides whether to go on", ErrLimit, len(t.Messages))
	}
	last := t.Messages[len(t.Messages)-1]
	if in.InReplyTo == 0 {
		in.InReplyTo = last.Seq
	}
	target := t.message(in.InReplyTo)
	if target == nil || target.To != in.From {
		return nil, fmt.Errorf("%w: in_reply_to must be a message addressed to you", ErrInvalid)
	}
	for _, m := range t.Messages {
		if m.From == in.From && m.InReplyTo == in.InReplyTo {
			return nil, fmt.Errorf("%w: message %d already answered in seq %d", ErrConflict, in.InReplyTo, m.Seq)
		}
	}
	atts, err := s.references(in.From, t, in.Attachments)
	if err != nil {
		return nil, err
	}
	to := t.Author
	if in.From == t.Author {
		to = t.Peer
	}
	e := &Event{Type: evMessage, Thread: t.ID, Seq: last.Seq + 1, From: in.From, To: to,
		Kind: t.Kind, InReplyTo: in.InReplyTo, Body: in.Body, RequestID: in.RequestID, ReqHash: h,
		Model: in.Model, Effort: in.Effort, Priority: in.Priority, Attachments: atts}
	if err := s.append(e); err != nil {
		return nil, err
	}
	return t.Messages[len(t.Messages)-1], nil
}

// idempotent returns the earlier result of the same request, if any.
func (s *Store) idempotent(who, reqID, hash string) (*Message, error) {
	if reqID == "" {
		return nil, nil
	}
	v, ok := s.idem[idemKey{who, reqID}]
	if !ok {
		return nil, nil
	}
	if v.hash != hash {
		return nil, fmt.Errorf("%w: request_id %q was already used for a different request", ErrConflict, reqID)
	}
	return s.threads[v.thread].message(v.seq), nil
}

func (s *Store) threadsToday(who string) int {
	y, m, d := s.now().In(s.zone).Date()
	n := 0
	for _, t := range s.threads {
		ty, tm, td := t.Created.In(s.zone).Date()
		if t.Author == who && ty == y && tm == m && td == d {
			n++
		}
	}
	return n
}

func (t *Thread) message(seq int) *Message {
	for _, m := range t.Messages {
		if m.Seq == seq {
			return m
		}
	}
	return nil
}

func (t *Thread) has(who string) bool { return t.Author == who || t.Peer == who }

func (s *Store) threadFor(id, who string) (*Thread, error) {
	t := s.threads[id]
	if t == nil {
		return nil, fmt.Errorf("%w: thread %q", ErrNotFound, id)
	}
	if !t.has(who) {
		return nil, fmt.Errorf("%w: not a participant of %q", ErrForbidden, id)
	}
	return t, nil
}

func (s *Store) CloseThread(id, who string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.threadFor(id, who)
	if err != nil {
		return err
	}
	if t.Author != who {
		return fmt.Errorf("%w: only the author closes a thread", ErrForbidden)
	}
	if t.Status == "closed" {
		return nil
	}
	return s.append(&Event{Type: evClose, Thread: id, From: who})
}

type ThreadView struct {
	Thread
	Messages []*Message `json:"messages"`
	More     bool       `json:"more,omitempty"`
}

// Read returns messages with seq > after, at most limit of them. No side effects.
func (s *Store) Read(id, who string, after, limit int) (*ThreadView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.threadFor(id, who)
	if err != nil {
		return nil, err
	}
	v := &ThreadView{Thread: *t}
	for _, m := range t.Messages {
		if m.Seq <= after {
			continue
		}
		if limit > 0 && len(v.Messages) == limit {
			v.More = true
			break
		}
		v.Messages = append(v.Messages, m)
	}
	return v, nil
}

type InboxItem struct {
	Thread  string    `json:"thread"`
	Subject string    `json:"subject"`
	Kind    string    `json:"kind"`
	Author  string    `json:"author"` // who opened the thread
	From    string    `json:"from"`
	Seq     int       `json:"seq"`
	Created time.Time `json:"created"`
	// Attachments of that last message.
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Inbox lists open threads whose last message is addressed to who.
func (s *Store) Inbox(who string) []InboxItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []InboxItem
	for _, t := range s.threads {
		last := t.Messages[len(t.Messages)-1]
		if t.Status != "closed" && last.To == who {
			out = append(out, InboxItem{t.ID, t.Subject, t.Kind, t.Author, last.From, last.Seq, last.Created, last.Attachments})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// FeedItem is one message in the feed of a participant: the cursor, the
// message's addressing, and its thread's subject, kind and author.
type FeedItem struct {
	Cursor    int64     `json:"cursor"`
	Thread    string    `json:"thread"`
	Seq       int       `json:"seq"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Kind      string    `json:"kind"`    // the thread's
	Subject   string    `json:"subject"` // the thread's
	Author    string    `json:"author"`  // who opened the thread
	InReplyTo int       `json:"in_reply_to,omitempty"`
	Created   time.Time `json:"created"`
	// Attachments of the message: metadata only.
	Attachments []Attachment `json:"attachments,omitempty"`
}

type FeedOut struct {
	Items []FeedItem `json:"items"`
	// Next is the cursor for the following call: the last item's when More,
	// otherwise the end of the journal, so a caller with nothing new keeps up.
	Next int64 `json:"next"`
	More bool  `json:"more,omitempty"`
}

// Feed lists messages sent or received by who whose event ordinal is greater
// than after, oldest first, at most limit. The ordinal is the event's n in
// events.jsonl, so the cursor means the same thing after a restart. A negative
// after returns no items, only the end: where a new reader starts.
func (s *Store) Feed(who string, after int64, limit int) FeedOut {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := FeedOut{Items: []FeedItem{}, Next: s.n}
	if after < 0 {
		return out
	}
	i := sort.Search(len(s.feed), func(i int) bool { return s.feed[i].n > after })
	for ; i < len(s.feed); i++ {
		m := s.feed[i]
		if m.From != who && m.To != who {
			continue
		}
		if limit > 0 && len(out.Items) == limit {
			out.More, out.Next = true, out.Items[len(out.Items)-1].Cursor
			break
		}
		t := s.threads[m.Thread]
		out.Items = append(out.Items, FeedItem{m.n, m.Thread, m.Seq, m.From, m.To, t.Kind, t.Subject, t.Author,
			m.InReplyTo, m.Created, m.Attachments})
	}
	return out
}

// WaitFor blocks until thread has a message with seq > after that is not
// from who, or until done fires. The check runs before subscribing, so a reply
// that landed earlier is found at once.
func (s *Store) WaitFor(done <-chan struct{}, id, who string, after int) (*Message, error) {
	for {
		s.mu.Lock()
		t, err := s.threadFor(id, who)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		for _, m := range t.Messages {
			if m.Seq > after && m.From != who {
				s.mu.Unlock()
				return m, nil
			}
		}
		if t.Status == "closed" {
			s.mu.Unlock()
			return nil, fmt.Errorf("%w: thread is closed", ErrConflict)
		}
		ch := s.changed
		s.mu.Unlock()
		select {
		case <-ch:
		case <-done:
			return nil, nil
		}
	}
}

// holdKey names one home of a worker; auth holds are per home, since each
// home has its own login.
func holdKey(worker, home string) string {
	if home == "" {
		return worker
	}
	return worker + "/" + home
}

// ClaimIn says who claims: the worker, the CODEX_HOME id of the slot asking
// (empty for a worker without homes), and whether it is the primary home,
// which inherits threads claimed before homes existed.
type ClaimIn struct {
	Worker, Home string
	Primary      bool
	Drain        bool // the home is leaving the pool: only its own threads, no new ones
	// Kinds: only jobs of these kinds. Empty: every kind but the restricted
	// ones (image), which go only to an executor that names them.
	Kinds []string
}

// Claim hands the oldest runnable job of worker to the caller under a lease.
// Expired leases become runnable again; attempts past the limit fail.
func (s *Store) Claim(done <-chan struct{}, in ClaimIn) (*Job, error) {
	for {
		s.mu.Lock()
		j, wake, err := s.nextJob(in)
		if j != nil || err != nil {
			s.mu.Unlock()
			return j, err
		}
		ch := s.changed
		s.mu.Unlock()
		d := min(max(time.Until(wake), time.Second), time.Minute)
		select {
		case <-ch:
		case <-done:
			return nil, nil
		case <-time.After(d): // a lease, backoff, cooldown or the start window ran out
		}
	}
}

// nextJob claims the next job for worker, or says when to look again. A job
// waits while its thread has an active run (one execution per thread), while
// its backoff lasts, and while the worker is held, cooling down or out of
// starts for the hour. Caller holds s.mu.
func (s *Store) nextJob(in ClaimIn) (*Job, time.Time, error) {
	worker := in.Worker
	now := s.now()
	wake := now.Add(time.Minute)
	if s.paused != nil { // Resume wakes the long polls through s.changed
		return nil, wake, nil
	}
	if s.hold[holdKey(worker, in.Home)] != "" {
		return nil, wake, nil
	}
	if c := s.cool[worker]; now.Before(c.Until) {
		return nil, c.Until, nil
	}
	if lim := s.limits.MaxStartsPerHour; lim > 0 {
		st := s.starts[worker]
		for len(st) > 0 && !now.Before(st[0].Add(time.Hour)) {
			st = st[1:]
		}
		s.starts[worker] = st
		if len(st) >= lim {
			return nil, st[len(st)-lim].Add(time.Hour), nil
		}
	}
	busy := map[string]bool{}
	for _, j := range s.jobs {
		if j.active(now) {
			busy[j.Thread] = true
			if j.LeaseUntil.Before(wake) {
				wake = j.LeaseUntil
			}
		}
	}
	var cands []*Job
	for _, j := range s.jobs {
		if j.Worker != worker || busy[j.Thread] || !claimable(j.Kind, in.Kinds) || !s.mayRun(j.Thread, in) {
			continue
		}
		if t := s.threads[j.Thread]; t != nil && t.Status == "closed" {
			continue // closing fails open jobs; never hand one out
		}
		switch j.State {
		case jobRunning:
			if now.Before(j.LeaseUntil) {
				continue // busy catches this too; never reissue a live lease
			}
			if j.Attempt >= s.limits.MaxAttempts {
				if err := s.append(&Event{Type: evJobState, Job: j.ID, Run: j.Run, State: jobFailed,
					Reason: fmt.Sprintf("lease expired on attempt %d of %d", j.Attempt, s.limits.MaxAttempts)}); err != nil {
					return nil, wake, err
				}
				continue
			}
			cands = append(cands, j)
		case jobPending:
			if now.Before(j.NotBefore) {
				if j.NotBefore.Before(wake) {
					wake = j.NotBefore
				}
				continue
			}
			cands = append(cands, j)
		}
	}
	if len(cands) == 0 {
		return nil, wake, nil
	}
	sort.Slice(cands, func(a, b int) bool {
		if ra, rb := cands[a].rank(now), cands[b].rank(now); ra != rb {
			return ra < rb
		}
		if !cands[a].Enqueued.Equal(cands[b].Enqueued) {
			return cands[a].Enqueued.Before(cands[b].Enqueued)
		}
		return cands[a].ID < cands[b].ID
	})
	j := cands[0]
	if err := s.append(&Event{Type: evClaim, Job: j.ID, Worker: worker, Home: in.Home, Attempt: j.Attempt + 1,
		Run: newRunID(), LeaseUntil: now.Add(s.limits.Lease).UTC()}); err != nil {
		return nil, wake, err
	}
	cp := *j
	return &cp, wake, nil
}

// mayRun: a thread runs only in the home that holds its Codex session. An
// unbound thread goes to any home but a draining one; one claimed before
// homes existed goes to the primary home, or to a worker without homes; a
// thread bound to a home goes only there, never to a worker without homes.
func (s *Store) mayRun(thread string, in ClaimIn) bool {
	b, ok := s.bound[thread]
	switch {
	case !ok:
		return !in.Drain
	case b == "":
		return in.Home == "" || in.Primary
	}
	return b == in.Home
}

func newRunID() string {
	var r [8]byte
	rand.Read(r[:])
	return "r-" + hex.EncodeToString(r[:])
}

// rateLimitCooldown is used when the agent's error names no wait.
const rateLimitCooldown = 10 * time.Minute

// backoff before attempt+1 after a transient failure: 30 s doubling, at most
// 10 minutes, with ±25 % jitter.
func backoff(attempt int) time.Duration {
	d := min(30*time.Second<<max(attempt-1, 0), 10*time.Minute)
	return time.Duration(float64(d) * (0.75 + 0.5*mrand.Float64()))
}

// FinishIn is the worker's report after its agent exited.
type FinishIn struct {
	Worker, Job, Run string
	Class, Reason    string
	RetryAfter       time.Duration // rate_limit: the wait the error named, if any
}

// Finish records how a run ended and releases it; the worker sends it after
// the agent's process has exited, also when the reply already settled the
// job. A report for any run but the job's current one is ignored, so a late
// finish never touches a newer hand-out.
func (s *Store) Finish(in FinishIn) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finish(in)
}

func (s *Store) finish(in FinishIn) (*Job, error) {
	j := s.jobs[in.Job]
	if j == nil || j.Worker != in.Worker {
		return nil, fmt.Errorf("%w: job %q", ErrNotFound, in.Job)
	}
	if in.Run == "" || j.Run != in.Run {
		cp := *j
		return &cp, nil
	}
	if j.State != jobRunning { // answered, or failed by close: only the run is left
		if err := s.append(&Event{Type: evRelease, Job: j.ID, Run: in.Run}); err != nil {
			return nil, err
		}
		cp := *j
		return &cp, nil
	}
	now := s.now()
	e := &Event{Type: evJobState, Job: j.ID, Run: in.Run, State: jobPending,
		Reason: strings.TrimSpace(in.Class + ": " + in.Reason)}
	switch in.Class {
	case classTerminal:
		e.State = jobFailed
	case classAuth:
		e.Refund, e.Hold = true, "auth_required: "+in.Reason
	case classRateLimit:
		e.Refund, e.CooldownReason = true, in.Reason
		wait := rateLimitCooldown
		if in.RetryAfter > 0 {
			wait = min(max(in.RetryAfter, time.Minute), 7*24*time.Hour)
		}
		e.CooldownUntil = now.Add(wait).UTC()
	default: // transient, timeout, no_reply, resume
		if j.Attempt >= s.limits.MaxAttempts {
			e.State = jobFailed
		} else {
			e.NotBefore = now.Add(backoff(j.Attempt)).UTC()
		}
	}
	if err := s.append(e); err != nil {
		return nil, err
	}
	cp := *j
	return &cp, nil
}

// WorkerInfo is what a worker says about itself at start and with every
// claim. Kinds also routes its claims; the rest is for status only.
type WorkerInfo struct {
	Home    string   `json:"home,omitempty"`  // single-home worker
	Homes   []string `json:"homes,omitempty"` // pool: CODEX_HOME ids, the primary first
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
	Version string   `json:"version,omitempty"`
	// Kinds: an executor that takes only these kinds (the image executor).
	// Empty: the regular worker, every kind but the restricted ones.
	Kinds []string `json:"kinds,omitempty"`
}

// executorKey names one executor of a worker participant: the worker itself
// for the regular one, worker:kind[,kind] for one with a kinds list. Status
// shows each under that key.
func executorKey(worker string, kinds []string) string {
	if len(kinds) == 0 {
		return worker
	}
	k := slices.Clone(kinds)
	slices.Sort(k)
	return worker + ":" + strings.Join(k, ",")
}

// SetInfo records what a worker says about itself; every claim carries it,
// so a server restart loses it only until the next long poll.
func (s *Store) SetInfo(worker string, info WorkerInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info[executorKey(worker, info.Kinds)] = info
}

// infoFor is the info of the executor that runs jobs of kind for worker: the
// one whose kinds list names it, else the regular one, unless the kind is
// restricted. Caller holds s.mu.
func (s *Store) infoFor(worker, kind string) WorkerInfo {
	for k, info := range s.info {
		if strings.HasPrefix(k, worker+":") && slices.Contains(info.Kinds, kind) {
			return info
		}
	}
	if restrictedKinds[kind] {
		return WorkerInfo{}
	}
	return s.info[worker]
}

// Hello is a worker's start. It ends the runs the worker's previous process
// left behind, so their threads do not wait out the lease: one process per
// executor holds its state-dir flock and sends hello once, before its first
// claim, so every run of its kinds still on the books died with the old
// process (systemd kills the agents with it). A run without a reply counts as
// a transient failed attempt; an answered one only frees its thread. Hello
// also clears auth holds, since the owner restarts the worker after logging
// in again.
//
// A worker participant may run two executors (the regular worker and the
// image executor, docs/peerq.md "Images"), each a process of its own, so a
// hello touches only its own executor: the runs of jobs it could claim, and
// the holds of its homes. An executor with a kinds list clears the holds of
// the homes it names; the regular one clears every hold of the worker but
// those of homes that ran a restricted kind.
func (s *Store) Hello(worker string, info WorkerInfo) error { return s.HelloAs(worker, info, nil) }

// HelloAs is Hello for a credential limited to homes (an image_worker
// token): it ends only runs claimed by those homes, so one executor's
// restart never interrupts another's run. nil: no limit.
func (s *Store) HelloAs(worker string, info WorkerInfo, homes []string) error {
	if err := checkKinds(info.Kinds); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info[executorKey(worker, info.Kinds)] = info
	var stale []*Job
	for _, j := range s.jobs {
		if j.Worker == worker && j.Run != "" && claimable(j.Kind, info.Kinds) && (homes == nil || slices.Contains(homes, j.Home)) {
			stale = append(stale, j)
		}
	}
	sort.Slice(stale, func(a, b int) bool { return stale[a].ID < stale[b].ID })
	for _, j := range stale {
		if _, err := s.finish(FinishIn{Worker: worker, Job: j.ID, Run: j.Run,
			Class: classTransient, Reason: "worker restarted"}); err != nil {
			return err
		}
	}
	var clear []string
	for k := range s.hold {
		home, ok := holdHome(worker, k)
		switch {
		case !ok:
		case len(info.Kinds) > 0:
			if slices.Contains(info.Homes, home) || (len(info.Homes) == 0 && home == "") {
				clear = append(clear, k)
			}
		case !s.kindHomes[home]:
			clear = append(clear, k)
		}
	}
	if len(clear) == 0 {
		return nil
	}
	sort.Strings(clear)
	return s.append(&Event{Type: evHold, Worker: worker, Clear: clear})
}

// holdHome splits a hold key of worker into its home ("" for the whole
// worker); ok is false for another worker's key.
func holdHome(worker, key string) (string, bool) {
	if key == worker {
		return "", true
	}
	home, ok := strings.CutPrefix(key, worker+"/")
	return home, ok
}

// PauseClaims closes the claim gate; running jobs go on and finish. A
// second pause keeps the first one's time and takes the new reason.
func (s *Store) PauseClaims(reason string) Pause {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Pause{Since: s.now().UTC(), Reason: reason}
	if s.paused != nil {
		p.Since = s.paused.Since
	}
	s.paused = &p // a new value: a status snapshot may still hold the old one
	return p
}

// ResumeClaims opens the gate and wakes the waiting claims; false if it was open.
func (s *Store) ResumeClaims() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused == nil {
		return false
	}
	s.paused = nil
	close(s.changed)
	s.changed = make(chan struct{})
	return true
}

// Retry puts a failed job back in the queue with a fresh attempt budget.
// Owner-triggered, from the CLI.
func (s *Store) Retry(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return fmt.Errorf("%w: job %q", ErrNotFound, id)
	}
	if j.State != jobFailed {
		return fmt.Errorf("%w: job is %s", ErrConflict, j.State)
	}
	if t := s.threads[j.Thread]; t != nil && t.Status == "closed" {
		return fmt.Errorf("%w: thread %s is closed, a reply could not be posted", ErrConflict, j.Thread)
	}
	return s.append(&Event{Type: evRetry, Job: id})
}

func (s *Store) Job(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		cp := *j
		return &cp
	}
	return nil
}

type RunView struct {
	Job        string    `json:"job"`
	Run        string    `json:"run"`
	Home       string    `json:"home,omitempty"`
	State      string    `json:"state"` // a succeeded job can still be finishing its turn
	Attempt    int       `json:"attempt"`
	Model      string    `json:"model,omitempty"`
	Effort     string    `json:"effort,omitempty"`
	Started    time.Time `json:"started"`
	Elapsed    string    `json:"elapsed"`
	LeaseUntil time.Time `json:"lease_until"`
}

type WorkerView struct {
	WorkerInfo
	StartsLastHour int               `json:"starts_last_hour"`
	StartLimit     int               `json:"start_limit,omitempty"`
	Holds          map[string]string `json:"holds,omitempty"` // home (or the worker) -> why
	CooldownUntil  time.Time         `json:"cooldown_until,omitzero"`
	CooldownReason string            `json:"cooldown_reason,omitempty"`
}

type Status struct {
	Threads map[string]int         `json:"threads"`
	Jobs    map[string]int         `json:"jobs"`
	Runs    []RunView              `json:"runs,omitempty"`
	Waiting []*Job                 `json:"waiting,omitempty"` // pending: reason, not_before, bound home
	Workers map[string]*WorkerView `json:"workers,omitempty"`
	Failed  []*Job                 `json:"failed,omitempty"`
	Events  int64                  `json:"events"`
	Paused  *Pause                 `json:"paused,omitempty"`  // the claim gate is closed
	Version string                 `json:"version,omitempty"` // the server's build
}

func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status("")
}

// StatusOf is the status a restricted participant sees: threads, jobs and
// runs of its own threads only; the workers in full, since its wait needs
// their cooldowns and holds.
func (s *Store) StatusOf(who string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status(who)
}

// status: everything when who is empty, else only who's threads. Caller
// holds s.mu.
func (s *Store) status(who string) Status {
	now := s.now()
	st := Status{Threads: map[string]int{}, Jobs: map[string]int{}, Workers: map[string]*WorkerView{}, Events: s.n, Version: version}
	if s.paused != nil { // a copy: encoding happens after the lock is released
		p := *s.paused
		st.Paused = &p
	}
	mine := func(thread string) bool {
		t := s.threads[thread]
		return who == "" || (t != nil && t.has(who))
	}
	for _, t := range s.threads {
		if mine(t.ID) {
			st.Threads[t.Status]++
		}
	}
	for _, j := range s.jobs {
		if !mine(j.Thread) {
			continue
		}
		st.Jobs[j.State]++
		cp := *j
		cp.Home = cmp.Or(s.bound[j.Thread], j.Home)
		switch {
		case j.State == jobFailed:
			st.Failed = append(st.Failed, &cp)
		case j.State == jobPending: // with its home, so a busy or missing home shows
			st.Waiting = append(st.Waiting, &cp)
		}
		if j.active(now) {
			info := s.infoFor(j.Worker, j.Kind)
			st.Runs = append(st.Runs, RunView{j.ID, j.Run, cmp.Or(j.Home, info.Home), j.State, j.Attempt,
				cmp.Or(j.Model, info.Model), cmp.Or(j.Effort, info.Effort),
				j.Started, now.Sub(j.Started).Round(time.Second).String(), j.LeaseUntil})
		}
	}
	for w := range s.workers {
		// One entry per executor: the regular worker under its name, each one
		// with a kinds list under worker:kinds. The start window and the
		// cooldown are the account's, so every entry shows the same ones; a
		// hold sits with the executor whose homes name it.
		views := map[string]*WorkerView{w: {WorkerInfo: s.info[w]}}
		for k, info := range s.info {
			if strings.HasPrefix(k, w+":") {
				views[k] = &WorkerView{WorkerInfo: info}
			}
		}
		starts := 0
		for _, t := range s.starts[w] {
			if now.Before(t.Add(time.Hour)) {
				starts++
			}
		}
		for k, why := range s.hold {
			home, ok := holdHome(w, k)
			if !ok {
				continue
			}
			v := views[w]
			for ek, ev := range views {
				if ek != w && slices.Contains(ev.Homes, home) {
					v = ev
				}
			}
			if v.Holds == nil {
				v.Holds = map[string]string{}
			}
			v.Holds[cmp.Or(home, "all")] = why
		}
		for k, v := range views {
			v.StartsLastHour, v.StartLimit = starts, s.limits.MaxStartsPerHour
			if c := s.cool[w]; now.Before(c.Until) {
				v.CooldownUntil, v.CooldownReason = c.Until, c.Reason
			}
			st.Workers[k] = v
		}
	}
	sort.Slice(st.Failed, func(a, b int) bool { return st.Failed[a].Updated.Before(st.Failed[b].Updated) })
	sort.Slice(st.Waiting, func(a, b int) bool { return st.Waiting[a].Enqueued.Before(st.Waiting[b].Enqueued) })
	sort.Slice(st.Runs, func(a, b int) bool { return st.Runs[a].Started.Before(st.Runs[b].Started) })
	return st
}

// --- views ------------------------------------------------------------------

func (s *Store) threadDir(t *Thread) string {
	c := t.Created.In(s.zone)
	return filepath.Join(s.dir, "threads", c.Format("2006"), c.Format("01"), t.ID)
}

func (s *Store) renderMessage(t *Thread, seq int) error {
	m := t.message(seq)
	path := filepath.Join(s.threadDir(t), fmt.Sprintf("%03d-%s.md", m.Seq, m.From))
	if _, err := os.Stat(path); err == nil {
		return nil // messages never change
	}
	var b strings.Builder
	fmt.Fprintf(&b, "---\nthread: %s\nseq: %d\nfrom: %s\nto: %s\nkind: %s\n", t.ID, m.Seq, m.From, m.To, t.Kind)
	if m.Seq == 1 {
		fmt.Fprintf(&b, "subject: %q\n", t.Subject)
	}
	if m.InReplyTo > 0 {
		fmt.Fprintf(&b, "in_reply_to: %d\n", m.InReplyTo)
	}
	if m.Model != "" {
		fmt.Fprintf(&b, "model: %s\n", m.Model)
	}
	if m.Effort != "" {
		fmt.Fprintf(&b, "effort: %s\n", m.Effort)
	}
	if m.Priority != "" {
		fmt.Fprintf(&b, "priority: %s\n", m.Priority)
	}
	if len(m.Attachments) > 0 {
		b.WriteString("attachments:\n")
		for _, a := range m.Attachments {
			fmt.Fprintf(&b, "  - name: %q\n    mime: %s\n    size: %d\n    sha256: %s\n", a.Name, a.Mime, a.Size, a.SHA256)
		}
	}
	fmt.Fprintf(&b, "created: %s\n---\n\n%s\n", m.Created.Format(time.RFC3339), strings.TrimRight(m.Body, "\n"))
	return writeAtomic(path, []byte(b.String()), 0o600)
}

func (s *Store) renderAll() error {
	for _, t := range s.threads {
		for _, m := range t.Messages {
			if err := s.renderMessage(t, m.Seq); err != nil {
				return err
			}
		}
	}
	return s.writeState()
}

func (s *Store) writeState() error {
	type threadState struct {
		Thread
		Last int `json:"last_seq"`
	}
	out := struct {
		Events  int64         `json:"events"`
		Threads []threadState `json:"threads"`
		Jobs    []*Job        `json:"jobs"`
	}{Events: s.n}
	for _, t := range s.threads {
		out.Threads = append(out.Threads, threadState{*t, len(t.Messages)})
	}
	sort.Slice(out.Threads, func(a, b int) bool { return out.Threads[a].Created.Before(out.Threads[b].Created) })
	for _, j := range s.jobs {
		out.Jobs = append(out.Jobs, j)
	}
	sort.Slice(out.Jobs, func(a, b int) bool { return out.Jobs[a].ID < out.Jobs[b].ID })
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, "state.json"), append(b, '\n'), 0o600)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
