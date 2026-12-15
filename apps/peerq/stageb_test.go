package main

// Stage B of roadmap/peerq-v2.md: run ownership, failure classes, the start
// window and the worker's session map, all on one slot.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func clockedStore(t *testing.T, dir string) (*Store, *time.Time) {
	t.Helper()
	s := testStore(t, dir)
	clock := time.Now()
	s.now = func() time.Time { return clock }
	return s, &clock
}

func claimNow(t *testing.T, s *Store) *Job {
	t.Helper()
	j, err := s.Claim(closedChan(), ClaimIn{Worker: "aldaman"})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func finishRun(t *testing.T, s *Store, j *Job, class string, retryAfter time.Duration) *Job {
	t.Helper()
	got, err := s.Finish(FinishIn{Worker: "aldaman", Job: j.ID, Run: j.Run, Class: class, Reason: "test", RetryAfter: retryAfter})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A reply settles the job at once, but the follow-up waits until the agent
// that wrote it has exited and the worker released the run.
func TestFollowUpWaitsForRelease(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	m := ask(t, s, "")
	j := claimNow(t, s)
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Job(j.ID); got.State != jobSucceeded || got.Run != j.Run {
		t.Fatalf("reply should settle the job and keep the run: %+v", got)
	}
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"}); err != nil {
		t.Fatal(err)
	}
	if got := claimNow(t, s); got != nil {
		t.Fatalf("follow-up handed out while the run is active: %+v", got)
	}
	if got := finishRun(t, s, j, classNoReply, 0); got.State != jobSucceeded || got.Run != "" {
		t.Fatalf("finish after reply should only release: %+v", got)
	}
	if got := claimNow(t, s); got == nil || got.Seq != 3 {
		t.Fatalf("follow-up after release: %+v", got)
	}
}

func TestExpiredLeaseFreesThread(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	m := ask(t, s, "")
	claimNow(t, s)
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
	*clock = clock.Add(26 * time.Minute) // the worker died without a finish
	if got := claimNow(t, s); got == nil || got.Seq != 3 {
		t.Fatalf("lease expiry should free the thread: %+v", got)
	}
}

// Manual retry restarts the attempt count; the old run's finish must not
// touch the new hand-out even though both are attempt 1.
func TestLateFinishAfterManualRetry(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	ask(t, s, "")
	r1 := claimNow(t, s)
	if got := finishRun(t, s, r1, classTerminal, 0); got.State != jobFailed || got.Attempt != 1 {
		t.Fatalf("terminal should fail at once: %+v", got)
	}
	if err := s.Retry(r1.ID); err != nil {
		t.Fatal(err)
	}
	r2 := claimNow(t, s)
	if r2 == nil || r2.Attempt != 1 || r2.Run == r1.Run {
		t.Fatalf("claim after retry: %+v", r2)
	}
	if got := finishRun(t, s, r1, classNoReply, 0); got.State != jobRunning || got.Run != r2.Run {
		t.Fatalf("late finish of the old run changed the new one: %+v", got)
	}
}

func TestRunOwnershipSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, _ := clockedStore(t, dir)
	m := ask(t, s, "")
	j := claimNow(t, s)
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
	s.Close()

	s2 := testStore(t, dir)
	if got := claimNow(t, s2); got != nil {
		t.Fatalf("restart forgot the active run: %+v", got)
	}
	if got := s2.Status(); len(got.Runs) != 1 || got.Runs[0].Run != j.Run || got.Runs[0].State != jobSucceeded {
		t.Fatalf("status runs after restart: %+v", got.Runs)
	}
	finishRun(t, s2, j, "", 0)
	if got := claimNow(t, s2); got == nil || got.Seq != 3 {
		t.Fatalf("after release: %+v", got)
	}
}

func TestTransientBackoff(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	ask(t, s, "")
	j := claimNow(t, s)
	got := finishRun(t, s, j, classTransient, 0)
	if got.State != jobPending || got.NotBefore.IsZero() {
		t.Fatalf("transient: %+v", got)
	}
	if d := got.NotBefore.Sub(*clock); d < 22*time.Second || d > 38*time.Second {
		t.Fatalf("first backoff %v, want 30s ±25%%", d)
	}
	if c := claimNow(t, s); c != nil {
		t.Fatalf("claimed during backoff: %+v", c)
	}
	if st := s.Status(); len(st.Waiting) != 1 {
		t.Fatalf("status waiting: %+v", st.Waiting)
	}
	*clock = got.NotBefore.Add(time.Second)
	if c := claimNow(t, s); c == nil || c.Attempt != 2 {
		t.Fatalf("after backoff: %+v", c)
	}
}

func TestRateLimitCooldown(t *testing.T) {
	dir := t.TempDir()
	s, clock := clockedStore(t, dir)
	ask(t, s, "a")
	j := claimNow(t, s)
	got := finishRun(t, s, j, classRateLimit, 5*time.Minute)
	if got.State != jobPending || got.Attempt != 0 {
		t.Fatalf("rate limit should refund the attempt: %+v", got)
	}
	*clock = clock.Add(time.Second)
	ask(t, s, "b") // the cooldown is the worker's, not the job's
	if c := claimNow(t, s); c != nil {
		t.Fatalf("claimed during cooldown: %+v", c)
	}
	if w := s.Status().Workers["aldaman"]; w.CooldownUntil.IsZero() {
		t.Fatalf("status cooldown: %+v", w)
	}
	s.Close()
	s2, clock2 := clockedStore(t, dir)
	*clock2 = *clock
	if c := claimNow(t, s2); c != nil {
		t.Fatalf("restart forgot the cooldown: %+v", c)
	}
	*clock2 = clock.Add(5*time.Minute + time.Second)
	if c := claimNow(t, s2); c == nil || c.ID != j.ID || c.Attempt != 1 {
		t.Fatalf("after cooldown: %+v", c)
	}
}

func TestAuthHoldUntilHello(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	ask(t, s, "")
	j := claimNow(t, s)
	finishRun(t, s, j, classAuth, 0)
	if c := claimNow(t, s); c != nil {
		t.Fatalf("claimed while auth is held: %+v", c)
	}
	if w := s.Status().Workers["aldaman"]; !strings.HasPrefix(w.Holds["all"], "auth_required") {
		t.Fatalf("status hold: %+v", w)
	}
	if err := s.Hello("aldaman", WorkerInfo{Home: "/h/.codex-peerq-1", Model: "gpt-6.1-sol", Effort: "medium"}); err != nil {
		t.Fatal(err)
	}
	if c := claimNow(t, s); c == nil || c.Attempt != 1 {
		t.Fatalf("after hello: %+v", c)
	}
}

// A reply that landed before the timeout wins over the timeout.
func TestTimeoutWithAcceptedReply(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	m := ask(t, s, "")
	j := claimNow(t, s)
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	if got := finishRun(t, s, j, classTimeout, 0); got.State != jobSucceeded || got.Run != "" {
		t.Fatalf("timeout after reply: %+v", got)
	}
}

func TestStartWindow(t *testing.T) {
	dir := t.TempDir()
	s, clock := clockedStore(t, dir)
	s.limits.MaxStartsPerHour = 2
	ask(t, s, "")
	first := *clock
	for i := range 2 {
		j := claimNow(t, s)
		if j == nil {
			t.Fatalf("claim %d", i)
		}
		finishRun(t, s, j, classTransient, 0)
		*clock = clock.Add(5 * time.Minute) // past the backoff
	}
	if c := claimNow(t, s); c != nil {
		t.Fatalf("third start inside the hour: %+v", c)
	}
	s.Close()
	lim := defaultLimits()
	lim.MaxStartsPerHour = 2
	s2, err := OpenStore(dir, []string{"aldaman"}, lim)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	at := clock.Add(0)
	s2.now = func() time.Time { return at }
	if c := claimNow(t, s2); c != nil {
		t.Fatalf("restart reset the window: %+v", c)
	}
	at = first.Add(time.Hour + time.Second)
	if c := claimNow(t, s2); c == nil || c.Attempt != 3 {
		t.Fatalf("after the oldest start left the window: %+v", c)
	}
}

func TestClassify(t *testing.T) {
	exit := fmt.Errorf("exit status 1")
	for _, c := range []struct {
		end  runEnd
		want string
	}{
		{runEnd{timedOut: true, exitErr: exit}, classTimeout},
		{runEnd{}, classNoReply},
		{runEnd{exitErr: exit, agentErr: `unexpected status 400 Bad Request: {"error":{"type":"invalid_request_error","message":"The 'gpt-nonexistent-9' model is not supported when using Codex with a ChatGPT account."}}`}, classTerminal},
		{runEnd{exitErr: exit, agentErr: "unexpected status 401 Unauthorized: refresh token was already used"}, classAuth},
		// Codex 0.163.0 refresh failures, verbatim (login/src/auth/manager.rs).
		{runEnd{exitErr: exit, agentErr: "Your access token could not be refreshed. Please log out and sign in again."}, classAuth},
		{runEnd{exitErr: exit, agentErr: "Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again."}, classAuth},
		{runEnd{exitErr: exit, agentErr: "Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again."}, classAuth},
		{runEnd{exitErr: exit, agentErr: "429 Too Many Requests: usage limit reached, try again in 12 minutes"}, classRateLimit},
		{runEnd{exitErr: exit, agentErr: "You’ve hit your usage limit. Try again at 3:04 PM."}, classRateLimit},
		{runEnd{exitErr: exit, agentErr: "stream disconnected before completion: connection reset by peer"}, classTransient},
		{runEnd{exitErr: exit}, classTransient},
		// Config and resume failures reach only stderr (exec/src/lib.rs).
		{runEnd{exitErr: exit, stderr: "Error loading config.toml: unknown variant `hgh`, expected one of `low`, `medium`, `high`\n"}, classTerminal},
		{runEnd{exitErr: exit, stderr: "Error parsing -c overrides: invalid value\n"}, classTerminal},
		{runEnd{exitErr: exit, stderr: "Error: Session not found: 0199-abc\n", resumed: true}, classResume},
		{runEnd{exitErr: exit, stderr: "warning: slow\nconnection refused\n"}, classTransient},
		// stderr does not override a clean exit, a read error does.
		{runEnd{stderr: "Error loading rules: x"}, classNoReply},
		{runEnd{scanErr: fmt.Errorf("token too long")}, classTransient},
	} {
		if got := classify(c.end); got.class != c.want {
			t.Errorf("%+v: got %s (%s), want %s", c.end, got.class, got.reason, c.want)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	loc := time.FixedZone("X", 3*3600)
	now := time.Date(2026, 10, 22, 14, 0, 30, 0, loc)
	for _, c := range []struct {
		msg  string
		want time.Duration
	}{
		{"try again in 12 minutes", 12 * time.Minute},
		{"Retry-After: 30", 30 * time.Second},
		{"You’ve hit your usage limit. Try again at 3:04 PM.", time.Hour + 3*time.Minute + 30*time.Second},
		{"Visit https://chatgpt.com/settings/usage to purchase more credits or try again at Oct 23rd, 2026 9:15 AM.", 19*time.Hour + 14*time.Minute + 30*time.Second},
		{"You’ve hit your usage limit. Try again later.", 0},
	} {
		if got := retryAfter(c.msg, now); got != c.want {
			t.Errorf("%q: %v, want %v", c.msg, got, c.want)
		}
	}
}

func testWorker(t *testing.T, script string) (*worker, string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(filepath.Join(state, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, "fake-agent")
	if err := os.WriteFile(agent, []byte("#!/bin/sh\ncat >/dev/null\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := &WorkerConfig{Codex: agent, Workdir: dir, State: state, MCPName: "peerq"}
	return &worker{cfg: cfg, cli: newAPIClient(&ClientConfig{URL: "http://127.0.0.1:1", Token: "test"}),
		timeout: 5 * time.Second, log: slog.New(slog.NewTextHandler(io.Discard, nil))}, state
}

// The order seen in the bogus-model run log: the session starts, then the
// turn fails with HTTP 400. Terminal, and the session id is kept.
func TestModelErrorAfterThreadStarted(t *testing.T) {
	w, _ := testWorker(t, `echo '{"type":"thread.started","thread_id":"sess-1"}'
echo '{"type":"turn.started"}'
echo '{"type":"error","message":"unexpected status 400 Bad Request: invalid_request_error: model is not supported"}'
echo '{"type":"turn.failed","error":{"message":"unexpected status 400 Bad Request: invalid_request_error: model is not supported"}}'
exit 1
`)
	o := w.runAgent(context.Background(), &Job{ID: "t#1", Thread: "t", Seq: 1}, 1, w.log)
	if o.class != classTerminal || !strings.Contains(o.reason, "400") {
		t.Fatalf("outcome: %+v", o)
	}
	if id, err := w.session("t"); err != nil || id != "sess-1" {
		t.Fatalf("session: %q %v", id, err)
	}
}

func TestSessionsConcurrentEdits(t *testing.T) {
	w, _ := testWorker(t, "")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.rememberSession(fmt.Sprintf("t%d", i), fmt.Sprintf("s%d", i))
		}()
	}
	wg.Wait()
	for i := range 20 {
		if id, _ := w.session(fmt.Sprintf("t%d", i)); id != fmt.Sprintf("s%d", i) {
			t.Fatalf("t%d lost: %q", i, id)
		}
	}
}

func TestBrokenSessionsNotOverwritten(t *testing.T) {
	w, state := testWorker(t, "")
	path := filepath.Join(state, "sessions.json")
	if err := os.WriteFile(path, []byte(`{"old": "sess-old"`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.rememberSession("new", "sess-new")
	if b, _ := os.ReadFile(path); string(b) != `{"old": "sess-old"` {
		t.Fatalf("broken map was overwritten: %s", b)
	}
	if o := w.runAgent(context.Background(), &Job{ID: "x#1", Thread: "x", Seq: 1}, 1, w.log); o.class != classTerminal {
		t.Fatalf("a broken map must stop the run: %+v", o)
	}
}

func TestRunTimeoutInsideLease(t *testing.T) {
	w := &worker{timeout: 20 * time.Minute}
	if d, ok := w.runTimeout(&Job{LeaseUntil: time.Now().Add(10 * time.Minute)}); !ok || d > 7*time.Minute+time.Second {
		t.Fatalf("timeout %v outlives the lease minus margin", d)
	}
	if d, ok := w.runTimeout(&Job{}); !ok || d != 20*time.Minute {
		t.Fatalf("no lease: %v", d)
	}
	for _, left := range []time.Duration{30 * time.Second, 2 * time.Minute, 3*time.Minute + 59*time.Second} {
		if d, ok := w.runTimeout(&Job{LeaseUntil: time.Now().Add(left)}); ok {
			t.Fatalf("%v of lease left: would run for %v", left, d)
		}
	}
}

func TestWorkerStateLock(t *testing.T) {
	dir := t.TempDir()
	l, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := lockDir(dir); err == nil {
		t.Fatal("second worker on one state dir")
	}
}

func TestPriorityWithAging(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	ask(t, s, "old normal")
	*clock = clock.Add(time.Second)
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "urgent", Body: "b", Priority: "high"}, participants); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "x", Body: "b", Priority: "urgent!"}, participants); err == nil {
		t.Fatal("bad priority accepted")
	}
	j := claimNow(t, s)
	if j == nil || j.Priority != "high" {
		t.Fatalf("high should go first: %+v", j)
	}
	finishRun(t, s, j, classTerminal, 0)

	// A normal job that waited past the aging limit ranks with a fresh high one.
	*clock = clock.Add(priorityAging)
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "urgent 2", Body: "b", Priority: "high"}, participants); err != nil {
		t.Fatal(err)
	}
	if j = claimNow(t, s); j == nil || j.Priority != "" {
		t.Fatalf("aged normal should beat a newer high: %+v", j)
	}
}

// A config error printed to stderr before any JSON event is terminal, not
// three transient attempts.
func TestStderrOnlyConfigError(t *testing.T) {
	w, _ := testWorker(t, "echo 'Error loading config.toml: unknown variant `hgh`' >&2\nexit 1\n")
	if o := w.runAgent(context.Background(), &Job{ID: "t#1", Thread: "t", Seq: 1}, 1, w.log); o.class != classTerminal || !strings.Contains(o.reason, "hgh") {
		t.Fatalf("outcome: %+v", o)
	}
}

func TestStderrResumeFailure(t *testing.T) {
	w, _ := testWorker(t, "echo 'Error: Session not found: sess-gone' >&2\nexit 1\n")
	if err := w.rememberSession("t", "sess-gone"); err != nil {
		t.Fatal(err)
	}
	if o := w.runAgent(context.Background(), &Job{ID: "t#3", Thread: "t", Seq: 3}, 1, w.log); o.class != classResume {
		t.Fatalf("outcome: %+v", o)
	}
}

// An event line over the scanner limit must not leave the agent blocked on a
// full pipe: the rest is drained, the run ends, and the error is reported.
func TestOversizedEventDrained(t *testing.T) {
	w, _ := testWorker(t, "head -c 17000000 /dev/zero | tr '\\0' 'x'\necho\necho '{\"type\":\"thread.started\",\"thread_id\":\"late\"}'\nexit 0\n")
	done := make(chan outcome, 1)
	go func() { done <- w.runAgent(context.Background(), &Job{ID: "t#1", Thread: "t", Seq: 1}, 1, w.log) }()
	select {
	case o := <-done:
		if o.class != classTransient || !strings.Contains(o.reason, "reading agent events") {
			t.Fatalf("outcome: %+v", o)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("agent blocked after an oversized event")
	}
}

func TestLeaseTooShortNotStarted(t *testing.T) {
	w, state := testWorker(t, "echo started >&2\n")
	o := w.runAgent(context.Background(), &Job{ID: "t#1", Thread: "t", Seq: 1, LeaseUntil: time.Now().Add(2 * time.Minute)}, 1, w.log)
	if o.class != classTransient {
		t.Fatalf("outcome: %+v", o)
	}
	if logs, _ := filepath.Glob(filepath.Join(state, "runs", "*")); len(logs) != 0 {
		t.Fatalf("agent was started: %v", logs)
	}
}

// Outcome and restriction are one journal line: no crash can leave a
// refunded, runnable job without its hold or cooldown.
func TestRestrictionInSameEvent(t *testing.T) {
	dir := t.TempDir()
	s, _ := clockedStore(t, dir)
	ask(t, s, "")
	j := claimNow(t, s)
	finishRun(t, s, j, classAuth, 0)
	s.Close()
	b, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"type":"job_state"`) || !strings.Contains(last, `"hold":"auth_required`) {
		t.Fatalf("last event: %s", last)
	}
	s2 := testStore(t, dir)
	if c := claimNow(t, s2); c != nil {
		t.Fatalf("hold lost on replay: %+v", c)
	}
}

// A v1 claim (no run id) replays with its lease and is not reissued early.
func TestLegacyClaimKeepsLease(t *testing.T) {
	dir := t.TempDir()
	s, clock := clockedStore(t, dir)
	m := ask(t, s, "")
	s.mu.Lock()
	err := s.append(&Event{Type: evClaim, Job: jobID(m.Thread, 1), Worker: "aldaman", Attempt: 1,
		LeaseUntil: clock.Add(25 * time.Minute).UTC()})
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, clock2 := clockedStore(t, dir)
	*clock2 = clock.Add(time.Minute)
	if c := claimNow(t, s2); c != nil {
		t.Fatalf("live v1 lease reissued: %+v", c)
	}
	*clock2 = clock.Add(26 * time.Minute)
	if c := claimNow(t, s2); c == nil || c.Attempt != 2 || c.Run == "" {
		t.Fatalf("after the v1 lease: %+v", c)
	}
}

func TestConcurrentClaimsOneJob(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	ask(t, s, "")
	var wg sync.WaitGroup
	got := make(chan *Job, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if j, _ := s.Claim(closedChan(), ClaimIn{Worker: "aldaman"}); j != nil {
				got <- j
			}
		}()
	}
	wg.Wait()
	close(got)
	if n := len(got); n != 1 {
		t.Fatalf("%d claims of one job", n)
	}
}

func TestStatusEffectiveModel(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	s.Hello("aldaman", WorkerInfo{Home: "/h/.codex-peerq-1", Model: "gpt-6.1-sol", Effort: "medium"})
	ask(t, s, "")
	claimNow(t, s)
	st := s.Status()
	if len(st.Runs) != 1 || st.Runs[0].Model != "gpt-6.1-sol" || st.Runs[0].Effort != "medium" || st.Runs[0].Home != "/h/.codex-peerq-1" {
		t.Fatalf("runs: %+v", st.Runs)
	}
}

// hello is not journalled; after a server restart the next claim restores
// the worker's home and defaults in status.
func TestClaimCarriesWorkerInfo(t *testing.T) {
	srv, st := testServer(t)
	cli := newAPIClient(&ClientConfig{URL: srv.URL, Token: tokAldaman})
	info := WorkerInfo{Home: "/h/.codex-peerq-1", Model: "gpt-6.1-sol", Effort: "medium"}
	if _, err := cli.post(context.Background(), "/api/claim?timeout=10ms", info, nil); err != nil {
		t.Fatal(err)
	}
	if w := st.Status().Workers["aldaman"]; w.Home != info.Home || w.Model != info.Model {
		t.Fatalf("worker info after claim: %+v", w)
	}
}

// A restarted worker's hello ends the runs its dead process left: an
// unanswered job goes back to the queue as a failed attempt, an answered
// one frees its thread, both at once instead of after the lease; the end
// survives a store restart.
func TestHelloEndsRunsOfDeadProcess(t *testing.T) {
	dir := t.TempDir()
	s, clock := clockedStore(t, dir)
	a := ask(t, s, "")
	ja := claimNow(t, s)
	*clock = clock.Add(time.Second)
	b, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "b", Body: "b"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	jb := claimNow(t, s)
	if ja == nil || jb == nil || jb.Thread != b.Thread {
		t.Fatalf("claims: %+v %+v", ja, jb)
	}
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: b.Thread, Body: "answer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: b.Thread, Body: "follow-up"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Hello("aldaman", WorkerInfo{}); err != nil {
		t.Fatal(err)
	}
	got := s.Job(ja.ID)
	if got.State != jobPending || got.Run != "" || got.Attempt != 1 || !strings.Contains(got.Reason, "worker restarted") {
		t.Fatalf("unanswered run after hello: %+v", got)
	}
	if got := s.Job(jb.ID); got.State != jobSucceeded || got.Run != "" {
		t.Fatalf("answered run after hello: %+v", got)
	}
	// The follow-up is free now; the retried job waits out its backoff.
	if got := claimNow(t, s); got == nil || got.Thread != b.Thread || got.Seq != 3 {
		t.Fatalf("follow-up after hello: %+v", got)
	}
	*clock = clock.Add(time.Minute)
	if got := claimNow(t, s); got == nil || got.ID != ja.ID || got.Attempt != 2 {
		t.Fatalf("retried job after backoff: %+v", got)
	}
	s.Close()
	r := testStore(t, dir)
	if got := r.Job(ja.ID); got.State != jobRunning || got.Attempt != 2 {
		t.Fatalf("replayed: %+v", got)
	}
	_ = a
}
