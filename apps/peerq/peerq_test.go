package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var participants = map[string]bool{"ginarr": true, "aldaman": true}

func testStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir, []string{"aldaman"}, defaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func ask(t *testing.T, s *Store, reqID string) *Message {
	t.Helper()
	m, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Kind: "review", Subject: "Review the briefing peer section",
		Body: "Please review.", RequestID: reqID}, participants)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAskReplyAndReplay(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	m := ask(t, s, "r1")
	if m.Seq != 1 || !strings.Contains(m.Thread, "review-the-briefing-peer-section") {
		t.Fatalf("bad ask: %+v", m)
	}
	// Same request id, same content: same message, no duplicate.
	again := ask(t, s, "r1")
	if again.Thread != m.Thread || again.Seq != 1 {
		t.Fatalf("idempotent ask returned %+v", again)
	}
	// Same id, different content: conflict.
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "x", Body: "other", RequestID: "r1"}, participants); !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	// The author cannot answer his own message.
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "self"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want invalid, got %v", err)
	}
	// Outsiders see nothing.
	if _, err := s.Read(m.Thread, "tgbot", 0, 0); !errors.Is(err, ErrForbidden) {
		t.Fatalf("want forbidden, got %v", err)
	}
	r, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, InReplyTo: 1, Body: "Looks fine.", RequestID: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Seq != 2 || r.To != "ginarr" {
		t.Fatalf("bad reply: %+v", r)
	}
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, InReplyTo: 1, Body: "Twice."}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second answer to the same message: want conflict, got %v", err)
	}
	if j := s.Job(jobID(m.Thread, 1)); j == nil || j.State != jobSucceeded {
		t.Fatalf("job not settled: %+v", j)
	}

	// Views exist and the log replays to the same state.
	files, _ := filepath.Glob(filepath.Join(dir, "threads", "*", "*", m.Thread, "*.md"))
	if len(files) != 2 || !strings.HasSuffix(files[1], "002-aldaman.md") {
		t.Fatalf("views: %v", files)
	}
	s.Close()
	s2 := testStore(t, dir)
	v, err := s2.Read(m.Thread, "ginarr", 0, 0)
	if err != nil || len(v.Messages) != 2 || v.Status != "answered" {
		t.Fatalf("replay: %+v %v", v, err)
	}
	if again := ask(t, s2, "r1"); again.Thread != m.Thread {
		t.Fatal("request ids lost on replay")
	}
}

func TestTornLastLine(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	m := ask(t, s, "")
	s.Close()
	f, _ := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"n":99,"type":"mess`)
	f.Close()
	s2 := testStore(t, dir)
	if v, err := s2.Read(m.Thread, "ginarr", 0, 0); err != nil || len(v.Messages) != 1 {
		t.Fatalf("after torn line: %+v %v", v, err)
	}
	if _, err := s2.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "ok"}); err != nil {
		t.Fatal(err)
	}
}

func TestLimits(t *testing.T) {
	s := testStore(t, t.TempDir())
	for i := range s.limits.MaxNewThreadsPerDay {
		if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "s", Body: fmt.Sprint(i)}, participants); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "s", Body: "one too many"}, participants); !errors.Is(err, ErrLimit) {
		t.Fatalf("thread over the daily limit: want limit, got %v", err)
	}
	// Aldaman's own budget is separate.
	m, err := s.Ask(AskIn{From: "aldaman", To: "ginarr", Subject: "s", Body: "q"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	// MaxMessagesPerThread messages per thread, then the owner decides.
	from := []string{"ginarr", "aldaman"}
	for i := range s.limits.MaxMessagesPerThread - 1 {
		if _, err := s.Reply(ReplyIn{From: from[i%2], Thread: m.Thread, Body: "x"}); err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
	}
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "x"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("message over the thread limit: want limit, got %v", err)
	}
}

func TestJobLeaseRetryAndFailure(t *testing.T) {
	s := testStore(t, t.TempDir())
	clock := time.Now()
	s.now = func() time.Time { return clock }
	m := ask(t, s, "")
	never := make(chan struct{})
	finish := func(j *Job, class string) *Job {
		t.Helper()
		got, err := s.Finish(FinishIn{Worker: "aldaman", Job: j.ID, Run: j.Run, Class: class, Reason: "x"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	j, _ := s.Claim(never, ClaimIn{Worker: "aldaman"})
	if j == nil || j.Attempt != 1 || j.Run == "" {
		t.Fatalf("claim: %+v", j)
	}
	// Exit 0 without a reply is not success: back to pending, after a backoff.
	if j2 := finish(j, classNoReply); j2.State != jobPending || j2.NotBefore.IsZero() || j2.Run != "" {
		t.Fatalf("finish without reply: %+v", j2)
	}
	clock = clock.Add(time.Minute)
	// Second attempt, lease expires.
	j1 := j
	if j, _ = s.Claim(never, ClaimIn{Worker: "aldaman"}); j == nil {
		t.Fatal("no second claim")
	}
	clock = clock.Add(30 * time.Minute)
	j2run := j
	if j, _ = s.Claim(never, ClaimIn{Worker: "aldaman"}); j == nil || j.Attempt != 3 || j.Run == j2run.Run {
		t.Fatalf("third claim after lease expiry: %+v", j)
	}
	// Late finishes from runs 1 and 2 are ignored.
	if got := finish(j1, classTransient); got.State != jobRunning || got.Run != j.Run {
		t.Fatalf("stale finish changed state: %+v", got)
	}
	if got := finish(j2run, classTransient); got.State != jobRunning {
		t.Fatalf("stale finish changed state: %+v", got)
	}
	if got := finish(j, classTransient); got.State != jobFailed {
		t.Fatalf("after max attempts: %+v", got)
	}
	if st := s.Status(); len(st.Failed) != 1 {
		t.Fatalf("status: %+v", st)
	}
	// Owner retry gives a fresh budget, and survives replay.
	if err := s.Retry(j.ID); err != nil {
		t.Fatal(err)
	}
	if j, _ = s.Claim(never, ClaimIn{Worker: "aldaman"}); j == nil || j.Attempt != 1 {
		t.Fatalf("claim after retry: %+v", j)
	}
	// A late reply from any attempt settles the job once; finish then only releases.
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	if got := finish(j, classNoReply); got.State != jobSucceeded || got.Run != "" {
		t.Fatalf("finish after reply: %+v", got)
	}
}

func TestWaitSeesEarlierReply(t *testing.T) {
	s := testStore(t, t.TempDir())
	m := ask(t, s, "")
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "early"})
	got, err := s.WaitFor(make(chan struct{}), m.Thread, "ginarr", 1)
	if err != nil || got == nil || got.Body != "early" {
		t.Fatalf("wait: %+v %v", got, err)
	}
	// And one that arrives later.
	done := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
		time.Sleep(50 * time.Millisecond)
		s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "late"})
	}()
	got, _ = s.WaitFor(done, m.Thread, "ginarr", 3)
	if got == nil || got.Body != "late" {
		t.Fatalf("late wait: %+v", got)
	}
}

// --- over HTTP, with the real MCP client and a fake agent -------------------

const (
	tokGinarr  = "ginarr-token"
	tokAldaman = "aldaman-token"
)

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func testServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	cfg := &ServeConfig{Participants: map[string]*Participant{
		"ginarr":  {TokenSHA256: sha(tokGinarr)},
		"aldaman": {TokenSHA256: sha(tokAldaman), Worker: true},
	}}
	s := testStore(t, t.TempDir())
	ts := httptest.NewServer(newServer(cfg, s, slog.New(slog.NewTextHandler(io.Discard, nil))).handler())
	t.Cleanup(ts.Close)
	return ts, s
}

func TestHTTPAuthAndOrigin(t *testing.T) {
	ts, _ := testServer(t)
	get := func(token, origin string) int {
		req, _ := http.NewRequest("GET", ts.URL+"/api/status", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get("", ""); c != 401 {
		t.Fatalf("no token: %d", c)
	}
	if c := get("wrong", ""); c != 401 {
		t.Fatalf("bad token: %d", c)
	}
	if c := get(tokGinarr, "https://evil.example"); c != 403 {
		t.Fatalf("foreign origin: %d", c)
	}
	if c := get(tokGinarr, "http://localhost:3000"); c != 200 {
		t.Fatalf("loopback origin: %d", c)
	}
}

func TestEndToEndWithFakeAgent(t *testing.T) {
	ts, store := testServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ginarr := &ClientConfig{URL: ts.URL, Token: tokGinarr}

	// Ginarr asks over MCP.
	out, err := callTool(ctx, ginarr, "ask", map[string]any{"to": "aldaman", "subject": "Check this",
		"kind": "question", "body": "Is 2+2 four?", "request_id": "q1"})
	if err != nil {
		t.Fatal(err)
	}
	var asked Message
	json.Unmarshal(out, &asked)
	if asked.Thread == "" {
		t.Fatalf("ask result: %s", out)
	}
	// A tool error comes back as an error, with the reason.
	if _, err := callTool(ctx, ginarr, "read", map[string]any{"thread": "nope"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("read unknown thread: %v", err)
	}

	// The fake agent: reads the prompt, answers with `peerq reply` over MCP.
	bin := buildBinary(t)
	agent := filepath.Join(t.TempDir(), "fake-codex")
	os.WriteFile(agent, []byte(`#!/bin/sh
prompt=$(cat)
thread=$(printf '%s\n' "$prompt" | sed -n 's/^Thread: //p')
seq=$(printf '%s\n' "$prompt" | sed -n 's/^Message to answer: seq //p')
echo '{"type":"thread.started","thread_id":"fake-session-1"}'
printf 'Yes, four.' | PEERQ_URL='`+ts.URL+`' "`+bin+`" reply "$thread" -in-reply-to "$seq" -request-id "$thread#$seq"
`), 0o755)

	wcfg := &WorkerConfig{Codex: agent, Workdir: t.TempDir(), State: t.TempDir(), Timeout: "20s", MCPName: "peerq",
		Args: []string{"exec"}, Resume: []string{"exec", "resume"}}
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	go runWorker(wctx, wcfg, &ClientConfig{URL: ts.URL, Token: tokAldaman}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Ginarr waits like `peerq wait` does.
	code, err := waitCmd(ctx, newAPIClient(ginarr), asked.Thread, 1, 20*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("wait: code %d err %v", code, err)
	}
	v, _ := store.Read(asked.Thread, "ginarr", 0, 0)
	if len(v.Messages) != 2 || v.Messages[1].Body != "Yes, four." || v.Messages[1].From != "aldaman" {
		t.Fatalf("thread: %+v", v.Messages)
	}
	deadline := time.Now().Add(5 * time.Second)
	for store.Job(jobID(asked.Thread, 1)).State != jobSucceeded && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if j := store.Job(jobID(asked.Thread, 1)); j.State != jobSucceeded {
		t.Fatalf("job: %+v", j)
	}
	// The worker records the session once the agent exits, after the reply.
	var b []byte
	for time.Now().Before(deadline) {
		if b, _ = os.ReadFile(filepath.Join(wcfg.State, "sessions.json")); strings.Contains(string(b), "fake-session-1") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(string(b), "fake-session-1") {
		t.Fatalf("session not remembered: %s", b)
	}
}

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "peerq")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// TestModelArgs: a model or effort named in the message reaches Codex; a
// message that names none runs on the worker default (Sol, medium).
func TestModelArgs(t *testing.T) {
	st := testStore(t, t.TempDir())
	if _, err := st.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "s", Body: "b", Model: `x" -c y="z`}, participants); !errors.Is(err, ErrInvalid) {
		t.Fatalf("quote in model name: want invalid, got %v", err)
	}
	m, err := st.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "s", Body: "b", Model: "gpt-6-luna", Effort: "low"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	if j := st.Job(jobID(m.Thread, 1)); j == nil || j.Model != "gpt-6-luna" || j.Effort != "low" {
		t.Fatalf("job did not keep model and effort: %+v", j)
	}

	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(filepath.Join(state, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, "fake-agent")
	if err := os.WriteFile(agent, []byte("#!/bin/sh\ncat >/dev/null\necho \"ARGS $*\" >&2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadWorkerConfig(filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Codex, cfg.Workdir, cfg.State = agent, dir, state
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &worker{cfg: cfg, cli: newAPIClient(&ClientConfig{URL: "http://127.0.0.1:1", Token: "test"}), timeout: 5 * time.Second, log: log}
	argsOf := func(name, model, effort string) string {
		j := &Job{ID: name + "#1", Thread: name, Seq: 1, Model: model, Effort: effort}
		if o := w.runAgent(context.Background(), j, 1, log); o.class != classNoReply {
			t.Fatalf("%s: %+v", name, o)
		}
		files, _ := filepath.Glob(filepath.Join(state, "runs", name+"_1-*"))
		if len(files) != 1 {
			t.Fatalf("%s: run logs %v", name, files)
		}
		b, _ := os.ReadFile(files[0])
		return string(b)
	}
	if a := argsOf("named", "gpt-6-luna", "low"); !strings.Contains(a, `model="gpt-6-luna"`) || !strings.Contains(a, `model_reasoning_effort="low"`) {
		t.Fatalf("named model: %s", a)
	}
	if a := argsOf("default", "", ""); !strings.Contains(a, `model="gpt-6.1-sol"`) || !strings.Contains(a, `model_reasoning_effort="medium"`) {
		t.Fatalf("default model: %s", a)
	}
	if a := argsOf("effort-only", "", "high"); !strings.Contains(a, `model="gpt-6.1-sol"`) || !strings.Contains(a, `model_reasoning_effort="high"`) {
		t.Fatalf("effort only: %s", a)
	}
}

func TestAgentEnvCodexHome(t *testing.T) {
	w := &worker{cfg: &WorkerConfig{CodexHome: "/h/.codex-peerq-1"}, cli: newAPIClient(&ClientConfig{Token: "t"})}
	if !slices.Contains(w.agentEnv(), "CODEX_HOME=/h/.codex-peerq-1") {
		t.Fatalf("no CODEX_HOME in %v", w.agentEnv())
	}
	w.cfg.CodexHome = ""
	for _, e := range w.agentEnv() {
		if strings.HasPrefix(e, "CODEX_HOME=") {
			t.Fatalf("unexpected %s", e)
		}
	}
}
