package main

// Stage C′ of roadmap/peerq-v2.md: a pool of CODEX_HOMEs, threads bound to
// the home that holds their Codex session.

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

func claimAs(t *testing.T, s *Store, home string, primary bool) *Job {
	t.Helper()
	j, err := s.Claim(closedChan(), ClaimIn{Worker: "aldaman", Home: home, Primary: primary})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestThreadBoundToHome(t *testing.T) {
	dir := t.TempDir()
	s, _ := clockedStore(t, dir)
	m := ask(t, s, "")
	j := claimAs(t, s, "codex-peerq-2", false)
	if j == nil || j.Home != "codex-peerq-2" {
		t.Fatalf("first claim: %+v", j)
	}
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	finishRun(t, s, j, "", 0)
	s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
	if c := claimAs(t, s, "codex-peerq-1", true); c != nil {
		t.Fatalf("follow-up went to another home: %+v", c)
	}
	if c := claimAs(t, s, "", false); c != nil {
		t.Fatalf("follow-up went to a worker without homes: %+v", c)
	}
	if st := s.Status(); len(st.Waiting) != 1 || st.Waiting[0].Seq != 3 || st.Waiting[0].Home != "codex-peerq-2" {
		t.Fatalf("status home: %+v", st.Waiting)
	}
	s.Close()
	s2, _ := clockedStore(t, dir)
	if c := claimAs(t, s2, "codex-peerq-1", true); c != nil {
		t.Fatalf("binding lost on replay: %+v", c)
	}
	if c := claimAs(t, s2, "codex-peerq-2", false); c == nil || c.Seq != 3 {
		t.Fatalf("own home: %+v", c)
	}
}

// A thread claimed before the pool has its session in the primary home.
func TestLegacyThreadGoesToPrimary(t *testing.T) {
	s, _ := clockedStore(t, t.TempDir())
	m := ask(t, s, "")
	j := claimNow(t, s) // no home: a single-home worker
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	finishRun(t, s, j, "", 0)
	s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
	if c := claimAs(t, s, "codex-peerq-2", false); c != nil {
		t.Fatalf("legacy thread went to a secondary home: %+v", c)
	}
	if c := claimAs(t, s, "codex-peerq-1", true); c == nil || c.Seq != 3 {
		t.Fatalf("primary: %+v", c)
	}
}

func TestHomesRunInParallel(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	ask(t, s, "one")
	*clock = clock.Add(time.Second)
	ask(t, s, "two")
	a := claimAs(t, s, "codex-peerq-1", true)
	b := claimAs(t, s, "codex-peerq-2", false)
	if a == nil || b == nil || a.Thread == b.Thread {
		t.Fatalf("two homes, two threads: %+v %+v", a, b)
	}
	if st := s.Status(); len(st.Runs) != 2 {
		t.Fatalf("runs: %+v", st.Runs)
	}
}

// auth_required belongs to one login; a rate limit to the whole account.
func TestHoldPerHomeCooldownShared(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	ask(t, s, "one")
	*clock = clock.Add(time.Second)
	ask(t, s, "two")
	a := claimAs(t, s, "codex-peerq-1", true)
	finishRun(t, s, a, classAuth, 0)
	if c := claimAs(t, s, "codex-peerq-1", true); c != nil {
		t.Fatalf("held home claimed: %+v", c)
	}
	b := claimAs(t, s, "codex-peerq-2", false)
	if b == nil {
		t.Fatal("a hold on one home stopped the other")
	}
	if w := s.Status().Workers["aldaman"]; !strings.HasPrefix(w.Holds["codex-peerq-1"], "auth_required") {
		t.Fatalf("status holds: %+v", w.Holds)
	}
	finishRun(t, s, b, classRateLimit, 5*time.Minute)
	s.Hello("aldaman", WorkerInfo{})
	for _, h := range []string{"codex-peerq-1", "codex-peerq-2"} {
		if c := claimAs(t, s, h, h == "codex-peerq-1"); c != nil {
			t.Fatalf("%s claimed during the shared cooldown: %+v", h, c)
		}
	}
	*clock = clock.Add(6 * time.Minute)
	if c := claimAs(t, s, "codex-peerq-1", true); c == nil {
		t.Fatal("hello should have lifted the hold")
	}
}

func TestMakeSlots(t *testing.T) {
	dir := t.TempDir()
	home := func(name string, login bool) string {
		h := filepath.Join(dir, name)
		os.MkdirAll(h, 0o700)
		if login {
			os.WriteFile(filepath.Join(h, "auth.json"), []byte("{}"), 0o600)
		}
		return h
	}
	state := filepath.Join(dir, "state")
	os.MkdirAll(state, 0o700)
	os.WriteFile(filepath.Join(state, "sessions.json"), []byte(`{"old":"sess-old"}`), 0o600)
	cfg := &WorkerConfig{State: state, Homes: []string{home(".codex-peerq-1", true), home(".codex-peerq-2", false), home(".codex-peerq-3", true)}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	slots, locks, err := makeSlots(cfg, newAPIClient(&ClientConfig{Token: "t"}), time.Minute, log)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 || slots[0].home != "codex-peerq-1" || !slots[0].primary || slots[1].home != "codex-peerq-3" || slots[1].primary {
		t.Fatalf("slots: %+v", slots)
	}
	if id, _ := slots[0].session("old"); id != "sess-old" {
		t.Fatal("the single-home map should move to the primary home")
	}
	if id, _ := slots[1].session("old"); id != "" {
		t.Fatal("a secondary home sees the primary's sessions")
	}
	if env := strings.Join(slots[1].agentEnv(), " "); !strings.Contains(env, "CODEX_HOME="+cfg.Homes[2]) {
		t.Fatalf("env: %s", env)
	}
	// A second worker (another state dir) cannot take a home in use.
	other := &WorkerConfig{State: t.TempDir(), Homes: []string{cfg.Homes[2]}}
	if _, _, err := makeSlots(other, nil, time.Minute, log); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("home shared by two workers: %v", err)
	}
	for _, l := range locks {
		l.Close()
	}
	// Back to a single home after a pool: refused, the maps are per home now.
	single := &WorkerConfig{State: state}
	if _, _, err := makeSlots(single, nil, time.Minute, log); err == nil {
		t.Fatal("pool state silently dropped")
	}
	alias := filepath.Join(dir, ".codex-peerq-alias")
	os.Symlink(cfg.Homes[0], alias)
	cfg.Homes = []string{cfg.Homes[0], alias}
	if _, _, err := makeSlots(cfg, nil, time.Minute, log); err == nil || !strings.Contains(err.Error(), "same directory") {
		t.Fatalf("symlinked alias accepted: %v", err)
	}
	cfg.Homes = []string{cfg.Homes[0], cfg.Homes[0]}
	if _, _, err := makeSlots(cfg, nil, time.Minute, log); err == nil {
		t.Fatal("duplicate home accepted")
	}
	cfg.Homes = []string{home(".codex-peerq-9", false)}
	if _, _, err := makeSlots(cfg, nil, time.Minute, log); err == nil {
		t.Fatal("no home with a login, but the worker would start")
	}
	tooMany := filepath.Join(dir, "w.json")
	b, _ := json.Marshal(map[string]any{"homes": []string{"a", "b", "c", "d", "e", "f", "g"}})
	os.WriteFile(tooMany, b, 0o600)
	if _, err := loadWorkerConfig(tooMany); err == nil {
		t.Fatal("seven homes accepted")
	}
}

// Two slots, two asks, a fake agent that takes a second: both answered in
// well under two seconds.
func TestPoolEndToEnd(t *testing.T) {
	ts, store := testServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ginarr := &ClientConfig{URL: ts.URL, Token: tokGinarr}
	var threads []string
	for _, q := range []string{"one", "two"} {
		out, err := callTool(ctx, ginarr, "ask", map[string]any{"to": "aldaman", "subject": q, "body": q, "request_id": q})
		if err != nil {
			t.Fatal(err)
		}
		var m Message
		json.Unmarshal(out, &m)
		threads = append(threads, m.Thread)
	}
	bin := buildBinary(t)
	dir := t.TempDir()
	agent := filepath.Join(dir, "fake-codex")
	os.WriteFile(agent, []byte(`#!/bin/sh
prompt=$(cat)
thread=$(printf '%s\n' "$prompt" | sed -n 's/^Thread: //p')
seq=$(printf '%s\n' "$prompt" | sed -n 's/^Message to answer: seq //p')
echo "{\"type\":\"thread.started\",\"thread_id\":\"s-$CODEX_HOME\"}"
sleep 1
printf "from $CODEX_HOME" | PEERQ_URL='`+ts.URL+`' "`+bin+`" reply "$thread" -in-reply-to "$seq" -request-id "$thread#$seq"
`), 0o755)
	var homes []string
	for _, h := range []string{".codex-peerq-1", ".codex-peerq-2"} {
		p := filepath.Join(dir, h)
		os.MkdirAll(p, 0o700)
		os.WriteFile(filepath.Join(p, "auth.json"), []byte("{}"), 0o600)
		homes = append(homes, p)
	}
	wcfg := &WorkerConfig{Codex: agent, Workdir: dir, State: filepath.Join(dir, "state"), Timeout: "20s", MCPName: "peerq",
		Args: []string{"exec"}, Resume: []string{"exec", "resume"}, Homes: homes}
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	start := time.Now()
	go runWorker(wctx, wcfg, &ClientConfig{URL: ts.URL, Token: tokAldaman}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	seen := map[string]bool{}
	for _, th := range threads {
		if code, err := waitCmd(ctx, newAPIClient(ginarr), th, 1, 20*time.Second); err != nil || code != 0 {
			t.Fatalf("wait %s: %d %v", th, code, err)
		}
		v, _ := store.Read(th, "ginarr", 1, 0)
		seen[v.Messages[0].Body] = true
	}
	if took := time.Since(start); took > 1900*time.Millisecond {
		t.Fatalf("two one-second jobs on two homes took %v", took)
	}
	if len(seen) != 2 {
		t.Fatalf("both answers from one home: %v", seen)
	}
}

// A home leaving the pool finishes its own threads and takes no new ones.
func TestDrainingHome(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	m := ask(t, s, "old")
	j := claimAs(t, s, "codex-peerq-2", false)
	s.Reply(ReplyIn{From: "aldaman", Thread: m.Thread, Body: "answer"})
	finishRun(t, s, j, "", 0)
	s.Reply(ReplyIn{From: "ginarr", Thread: m.Thread, Body: "follow-up"})
	*clock = clock.Add(time.Second)
	ask(t, s, "new")
	drain := func() *Job {
		c, err := s.Claim(closedChan(), ClaimIn{Worker: "aldaman", Home: "codex-peerq-2", Drain: true})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := drain(); c == nil || c.Thread != m.Thread {
		t.Fatalf("draining home should take its own follow-up: %+v", c)
	}
	if c := drain(); c != nil {
		t.Fatalf("draining home took a new thread: %+v", c)
	}
	if c := claimAs(t, s, "codex-peerq-1", true); c == nil || c.Thread == m.Thread {
		t.Fatalf("the new thread goes to an active home: %+v", c)
	}
}

func TestWaitStalled(t *testing.T) {
	now := time.Now()
	th := "t1"
	base := func() *Status {
		return &Status{Workers: map[string]*WorkerView{"aldaman": {WorkerInfo: WorkerInfo{Homes: []string{"h1", "h2"}}}},
			Waiting: []*Job{{ID: "t1#3", Thread: th, Seq: 3, Worker: "aldaman"}}}
	}
	if code, _ := stalled(base(), th, 1, now); code != 0 {
		t.Fatalf("plain pending job: %d", code)
	}
	st := base()
	st.Workers["aldaman"].CooldownUntil = now.Add(time.Hour)
	if code, why := stalled(st, th, 1, now); code != 3 || !strings.Contains(why, "rate-limited") {
		t.Fatalf("cooldown: %d %s", code, why)
	}
	st = base()
	st.Workers["aldaman"].Holds = map[string]string{"h1": "auth_required: x"}
	if code, _ := stalled(st, th, 1, now); code != 0 {
		t.Fatal("one held home of two: the other can take an unbound job")
	}
	st.Waiting[0].Home = "h1"
	if code, _ := stalled(st, th, 1, now); code != 3 {
		t.Fatal("bound to the held home")
	}
	st = base()
	st.Workers["aldaman"].Holds = map[string]string{"h1": "a", "h2": "b"}
	if code, _ := stalled(st, th, 1, now); code != 3 {
		t.Fatal("every home held")
	}
	st = base()
	st.Waiting = nil
	st.Failed = []*Job{{ID: "t1#3", Thread: th, Seq: 3, Reason: "terminal: 400"}}
	if code, why := stalled(st, th, 1, now); code != 1 || !strings.Contains(why, "400") {
		t.Fatalf("failed: %d %s", code, why)
	}
	if code, _ := stalled(st, th, 5, now); code != 0 {
		t.Fatal("an older failed job is not the one awaited")
	}
}
