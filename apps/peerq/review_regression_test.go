package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression tests from Aldaman's review of peerq v1 (2026-10-21). Each one
// failed on the reviewed snapshot; the replay test is adapted to the chosen
// fix (an unterminated tail is dropped, not completed).
func TestReviewReplayCompleteJSONWithoutNewline(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir, []string{"aldaman"}, defaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	prior := ask(t, s, "first")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Preserve the acknowledged prefix. Model an unacknowledged second ask
	// whose JSON reached disk before a crash, but whose newline did not.
	// It was never acknowledged, so it must be dropped, not resurrected.
	tail, err := json.Marshal(&Event{N: 2, TS: time.Now().UTC(), Type: evMessage, Thread: "torn-tail", Seq: 1, From: "ginarr", To: "aldaman", Kind: "question", Subject: "tail", Body: "unacknowledged ask"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, tail...), 0600); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir, []string{"aldaman"}, defaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read("torn-tail", "ginarr", 0, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unacknowledged tail resurrected: err=%v", err)
	}
	after, err := s.Reply(ReplyIn{From: "aldaman", Thread: prior.Thread, InReplyTo: 1, Body: "acknowledged reply"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir, []string{"aldaman"}, defaultLimits())
	if err != nil {
		t.Fatalf("restart after accepted reply: %v", err)
	}
	defer s.Close()
	v, err := s.Read(prior.Thread, "ginarr", 0, 0)
	if err != nil || len(v.Messages) != 2 || v.Messages[1].Body != after.Body {
		t.Fatalf("acknowledged history lost after second restart: view=%+v err=%v", v, err)
	}
}

// TestThreadIDCollisionRetries forces the 4-byte suffix to repeat once: the
// second ask must get a fresh id, not land in the first thread.
func TestThreadIDCollisionRetries(t *testing.T) {
	old := rand.Reader
	rand.Reader = bytes.NewReader([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	defer func() { rand.Reader = old }()
	s := testStore(t, t.TempDir())
	s.now = func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }
	a, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "same subject", Body: "first body", RequestID: "first"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "same subject", Body: "second body", RequestID: "second"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	if a.Thread == b.Thread || b.Body != "second body" || len(s.jobs) != 2 {
		t.Fatalf("distinct asks merged: first=%+v second=%+v jobs=%d", a, b, len(s.jobs))
	}
	if !strings.HasSuffix(b.Thread, "-00000001") {
		t.Fatalf("second id %q did not come from the retry", b.Thread)
	}
}

func TestReviewThreadIDCollision(t *testing.T) {
	old := rand.Reader
	// Force two equal 16-bit suffixes, then supply a distinct value for a
	// corrected implementation which retries collisions.
	rand.Reader = bytes.NewReader([]byte{0, 0, 0, 0, 0, 1, 0, 2, 0, 3})
	defer func() { rand.Reader = old }()
	s := testStore(t, t.TempDir())
	s.now = func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }
	a, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "same subject", Body: "first body", RequestID: "first"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "same subject", Body: "second body", RequestID: "second"}, participants)
	if err != nil {
		return
	} // An explicit collision rejection is safe too.
	if a.Thread == b.Thread || b.Body != "second body" {
		t.Fatalf("distinct asks merged: first=%+v second_return=%+v jobs=%d", a, b, len(s.jobs))
	}
}

func TestReviewRetryClosedThread(t *testing.T) {
	s := testStore(t, t.TempDir())
	m := ask(t, s, "close-retry")
	if err := s.CloseThread(m.Thread, "ginarr"); err != nil {
		t.Fatal(err)
	}
	id := jobID(m.Thread, 1)
	if err := s.Retry(id); err != nil {
		if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		return
	}
	done := make(chan struct{})
	close(done)
	j, err := s.Claim(done, ClaimIn{Worker: "aldaman"})
	_, replyErr := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "cannot deliver"})
	t.Fatalf("retry accepted closed thread; claim=%+v claim_err=%v reply_err=%v", j, err, replyErr)
}

func TestReviewExclusiveStoreWriter(t *testing.T) {
	dir := t.TempDir()
	s1 := testStore(t, dir)
	m := ask(t, s1, "single-writer")
	s2, err := OpenStore(dir, []string{"aldaman"}, defaultLimits())
	if err != nil {
		return
	} // Exclusive lock must refuse a second writer.
	defer s2.Close()
	r1, e1 := s1.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, InReplyTo: 1, Body: "answer A"})
	r2, e2 := s2.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, InReplyTo: 1, Body: "answer B"})
	if e1 == nil && e2 == nil {
		t.Fatalf("two writers accepted duplicate seq: first=%+v second=%+v", r1, r2)
	}
}

func TestReviewWaitTotalDeadline(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(350 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	start := time.Now()
	code, err := waitCmd(context.Background(), newAPIClient(&ClientConfig{URL: ts.URL, Token: "test"}), "test", 1, 20*time.Millisecond)
	elapsed := time.Since(start)
	if code != 2 || err != nil {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("20ms total timeout took %v; request has no deadline", elapsed)
	}
}

func TestReviewManualRetryPreservesRunLogs(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(filepath.Join(state, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, "fake-agent")
	if err := os.WriteFile(agent, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REVIEW_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &WorkerConfig{Codex: agent, Workdir: dir, State: state, MCPName: "peerq", Env: []string{"REVIEW_MARKER=FIRST_ATTEMPT"}}
	w := &worker{cfg: cfg, cli: newAPIClient(&ClientConfig{URL: "http://127.0.0.1:1", Token: "test"}), timeout: time.Second, log: log}
	j := &Job{ID: "thread#1", Thread: "thread", Seq: 1}
	if o := w.runAgent(context.Background(), j, 1, log); o.class != classNoReply {
		t.Fatalf("%+v", o)
	}
	cfg.Env = []string{"REVIEW_MARKER=AFTER_MANUAL_RETRY"}
	// Store.Retry resets Attempt to zero, so the next Claim uses attempt 1.
	if o := w.runAgent(context.Background(), j, 1, log); o.class != classNoReply {
		t.Fatalf("%+v", o)
	}
	files, err := filepath.Glob(filepath.Join(state, "runs", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	if !strings.Contains(all.String(), "FIRST_ATTEMPT") {
		t.Fatalf("original run log overwritten by manual retry: files=%v content=%q", files, all.String())
	}
}
