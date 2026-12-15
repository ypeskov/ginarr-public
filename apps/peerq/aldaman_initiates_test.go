package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Plan docs/roadmap/aldaman-initiates.md, stage 1.

func jobsOf(s *Store) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for id := range s.jobs {
		out[id] = true
	}
	return out
}

func TestWorkerGetsNoJobsInItsOwnThread(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)

	// Aldaman opens a thread to Ginarr (not a worker): no job.
	q, err := s.Ask(AskIn{From: "aldaman", To: "ginarr", Subject: "a question", Body: "q?"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	// Ginarr answers by hand: addressed to aldaman, a worker, but the
	// thread is aldaman's own, so no job for its queue agent.
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: q.Thread, Body: "answer"}); err != nil {
		t.Fatal(err)
	}
	// Aldaman follows up, Ginarr answers again: still no job.
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: q.Thread, Body: "more?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: q.Thread, Body: "more."}); err != nil {
		t.Fatal(err)
	}
	// Ginarr's own thread to aldaman keeps its jobs, follow-ups included.
	m := ask(t, s, "")
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{jobID(m.Thread, 1): true, jobID(m.Thread, 3): true}
	check := func(s *Store, when string) {
		t.Helper()
		got := jobsOf(s)
		if len(got) != len(want) {
			t.Fatalf("%s: jobs %v, want %v", when, got, want)
		}
		for id := range want {
			if !got[id] {
				t.Fatalf("%s: jobs %v, want %v", when, got, want)
			}
		}
	}
	check(s, "live")
	s.Close()
	check(testStore(t, dir), "after replay")
}

func TestInboxNamesAuthor(t *testing.T) {
	s := testStore(t, t.TempDir())
	q, _ := s.Ask(AskIn{From: "aldaman", To: "ginarr", Subject: "x", Body: "y"}, participants)
	in := s.Inbox("ginarr")
	if len(in) != 1 || in[0].Thread != q.Thread || in[0].Author != "aldaman" || in[0].From != "aldaman" {
		t.Fatalf("inbox %+v", in)
	}
	s.Reply(ReplyIn{From: "ginarr", Thread: q.Thread, Body: "z"})
	if in := s.Inbox("ginarr"); len(in) != 0 {
		t.Fatalf("answered thread still in inbox: %+v", in)
	}
}

func TestMCPWait(t *testing.T) {
	old := mcpWaitMax
	mcpWaitMax = 300 * time.Millisecond
	defer func() { mcpWaitMax = old }()
	ts, store := testServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	aldaman := &ClientConfig{URL: ts.URL, Token: tokAldaman}
	wait := func(thread string, after int) waitOut {
		t.Helper()
		raw, err := callTool(ctx, aldaman, "wait", map[string]any{"thread": thread, "after_seq": after})
		if err != nil {
			t.Fatal(err)
		}
		var w waitOut
		json.Unmarshal(raw, &w)
		return w
	}
	q, err := store.Ask(AskIn{From: "aldaman", To: "ginarr", Subject: "x", Body: "y"}, participants)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if w := wait(q.Thread, 1); w.Status != "timeout" || time.Since(start) > 5*time.Second {
		t.Fatalf("no answer: %+v after %s", w, time.Since(start))
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		store.Reply(ReplyIn{From: "ginarr", Thread: q.Thread, Body: "here"})
	}()
	if w := wait(q.Thread, 1); w.Status != "answer" || w.Message == nil || w.Message.Body != "here" {
		t.Fatalf("answer: %+v", w)
	}
	// A stored answer is found at once.
	if w := wait(q.Thread, 1); w.Status != "answer" {
		t.Fatalf("stored answer: %+v", w)
	}
	store.CloseThread(q.Thread, "aldaman")
	if w := wait(q.Thread, 2); w.Status != "closed" {
		t.Fatalf("closed: %+v", w)
	}
	// Ginarr waiting on a failed job of aldaman's worker hears so.
	m := ask(t, store, "")
	store.mu.Lock()
	store.jobs[jobID(m.Thread, 1)].State, store.jobs[jobID(m.Thread, 1)].Reason = jobFailed, "boom"
	store.mu.Unlock()
	raw, err := callTool(ctx, &ClientConfig{URL: ts.URL, Token: tokGinarr}, "wait", map[string]any{"thread": m.Thread, "after_seq": 1})
	var w waitOut
	json.Unmarshal(raw, &w)
	if err != nil || w.Status != "failed" || !strings.Contains(w.Reason, "boom") {
		t.Fatalf("failed job: %+v %v", w, err)
	}
}

func TestNotifier(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "send")
	// Fails for the subject "bad", appends its argv otherwise.
	os.WriteFile(script, []byte(`#!/bin/sh
[ "$4" = bad ] && exit 1
printf '%s|%s|%s|%s|%s\n' "$1" "$2" "$3" "$4" "$5" >> "`+out+`"
`), 0o755)
	items := []InboxItem{
		{Thread: "t1", Seq: 1, Kind: "idea", Author: "aldaman", From: "aldaman", Subject: `$(touch pwned) "q"`},
		{Thread: "t2", Seq: 1, Kind: "bug", Author: "aldaman", From: "aldaman", Subject: "bad"},
		{Thread: "t3", Seq: 2, Kind: "question", Author: "ginarr", From: "aldaman", Subject: "answer to Ginarr"},
	}
	var pollErr error
	inbox := func(context.Context) ([]InboxItem, error) { return items, pollErr }
	cfg := &NotifyConfig{Exec: []string{script}, From: "aldaman", Every: "1s", Timeout: "5s", State: dir}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n, err := newNotifier(cfg, inbox, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	calls := func() []string {
		b, _ := os.ReadFile(out)
		return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", "_"))
	}

	n.tick(ctx)
	// t1 sent with its subject intact; t2 failed but did not block t1;
	// t3 is Ginarr's own thread and is skipped.
	if c := calls(); len(c) != 1 || c[0] != `t1|1|idea|$(touch_pwned)_"q"|aldaman` {
		t.Fatalf("calls %q", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("subject ran through a shell")
	}
	if n.fails["t2#1"] != 1 || n.retryAt["t2#1"].IsZero() {
		t.Fatalf("t2 not scheduled for retry: %v %v", n.fails, n.retryAt)
	}

	// Restart: sent survives, nothing is sent twice.
	n2, err := newNotifier(cfg, inbox, log)
	if err != nil {
		t.Fatal(err)
	}
	n2.tick(ctx)
	if c := calls(); len(c) != 1 {
		t.Fatalf("resent after restart: %q", c)
	}

	// A failed poll prunes nothing.
	pollErr = io.ErrUnexpectedEOF
	n2.tick(ctx)
	if _, ok := n2.sent["t1#1"]; !ok {
		t.Fatal("failed poll pruned sent")
	}
	// Answered: t1 leaves the inbox and sent; Aldaman's follow-up (seq 3) is new.
	pollErr = nil
	items = []InboxItem{{Thread: "t1", Seq: 3, Kind: "idea", Author: "aldaman", From: "aldaman", Subject: "q"}}
	n2.tick(ctx)
	if _, ok := n2.sent["t1#1"]; ok {
		t.Fatal("answered item not pruned")
	}
	if c := calls(); len(c) != 2 || !strings.HasPrefix(c[1], "t1|3|") {
		t.Fatalf("follow-up: %q", c)
	}

	// A broken sent.json stops the notifier instead of re-sending.
	os.WriteFile(filepath.Join(dir, "sent.json"), []byte("{"), 0o600)
	if _, err := newNotifier(cfg, inbox, log); err == nil {
		t.Fatal("broken sent.json accepted")
	}
}
