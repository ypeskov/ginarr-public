package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The live-session channel and the two-way notify feed (docs/peerq.md,
// "Threads Aldaman opens").

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// --- feed --------------------------------------------------------------------

func TestFeedParticipantsAndCursor(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	three := map[string]bool{"ginarr": true, "aldaman": true, "carol": true}
	g := ask(t, s, "")                                                  // ginarr -> aldaman
	s.Reply(ReplyIn{From: "aldaman", Thread: g.Thread, Body: "answer"}) // aldaman -> ginarr
	c, _ := s.Ask(AskIn{From: "aldaman", To: "carol", Subject: "not yours", Body: "x"}, three)
	a, _ := s.Ask(AskIn{From: "aldaman", To: "ginarr", Kind: "idea", Subject: "for Ginarr", Body: "y"}, three)

	f := s.Feed("ginarr", 0, 0)
	if len(f.Items) != 3 || f.More {
		t.Fatalf("ginarr feed: %+v", f)
	}
	for _, it := range f.Items {
		if it.Thread == c.Thread {
			t.Fatal("ginarr sees carol's thread")
		}
	}
	if it := f.Items[2]; it.Thread != a.Thread || it.From != "aldaman" || it.To != "ginarr" || it.Kind != "idea" ||
		it.Subject != "for Ginarr" || it.Author != "aldaman" || it.Seq != 1 {
		t.Fatalf("item: %+v", it)
	}
	if f.Items[1].Kind != "review" || f.Items[1].Seq != 2 || f.Items[1].InReplyTo != 1 {
		t.Fatalf("reply carries the thread's kind: %+v", f.Items[1])
	}
	if cf := s.Feed("carol", 0, 0); len(cf.Items) != 1 || cf.Items[0].Thread != c.Thread {
		t.Fatalf("carol feed: %+v", cf)
	}
	// A negative cursor gives only the end; the end is past every message.
	if e := s.Feed("ginarr", -1, 0); len(e.Items) != 0 || e.Next != f.Next || e.Next < f.Items[2].Cursor {
		t.Fatalf("end: %+v vs %+v", e, f)
	}
	// Pages of one: each Next is the last item's cursor, nothing skipped.
	var paged []FeedItem
	for after := int64(0); ; {
		p := s.Feed("ginarr", after, 1)
		paged = append(paged, p.Items...)
		after = p.Next
		if !p.More {
			break
		}
	}
	if len(paged) != 3 || paged[2].Cursor != f.Items[2].Cursor {
		t.Fatalf("paged: %+v", paged)
	}

	// Restart: the same cursors come back from the journal, and a new
	// message lands after them.
	mid := f.Items[0].Cursor
	s.Close()
	s2 := testStore(t, dir)
	f2 := s2.Feed("ginarr", mid, 0)
	if len(f2.Items) != 2 || f2.Items[0].Cursor != f.Items[1].Cursor || f2.Items[1].Cursor != f.Items[2].Cursor {
		t.Fatalf("after replay: %+v, before %+v", f2.Items, f.Items[1:])
	}
	s2.Reply(ReplyIn{From: "ginarr", Thread: a.Thread, Body: "z"})
	f3 := s2.Feed("ginarr", f.Next, 0)
	if len(f3.Items) != 1 || f3.Items[0].From != "ginarr" || f3.Items[0].Cursor <= f.Next {
		t.Fatalf("new after restart: %+v", f3)
	}
}

func TestFeedHTTP(t *testing.T) {
	ts, store := testServer(t)
	get := func(token, q string) (int, FeedOut) {
		req, _ := http.NewRequest("GET", ts.URL+"/api/feed"+q, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out FeedOut
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	ask(t, store, "")
	if code, _ := get("", "?after=0"); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := get(tokGinarr, "?after=x"); code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d", code)
	}
	if code, _ := get(tokGinarr, ""); code != http.StatusBadRequest {
		t.Fatalf("no cursor: %d", code)
	}
	code, end := get(tokGinarr, "?after=end")
	if code != 200 || len(end.Items) != 0 || end.Next == 0 {
		t.Fatalf("end: %d %+v", code, end)
	}
	if code, all := get(tokAldaman, "?after=0"); code != 200 || len(all.Items) != 1 || all.Items[0].To != "aldaman" {
		t.Fatalf("aldaman: %d %+v", code, all)
	}
}

// --- notify, feed mode ---------------------------------------------------------

func TestFeedNotifier(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	os.MkdirAll(state, 0o700)
	os.WriteFile(filepath.Join(state, "sent.json"), []byte(`{"old#1":"2026-10-23T00:00:00Z"}`+"\n"), 0o600)
	out := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "send")
	// Fails while the file "broken" exists, for seq 1 of the subject "bad".
	os.WriteFile(script, []byte(`#!/bin/sh
[ "$4" = bad ] && [ "$2" = 1 ] && [ -e "`+dir+`/broken" ] && exit 1
printf '%s|%s|%s|%s|%s|%s\n' "$1" "$2" "$3" "$4" "$5" "$6" >> "`+out+`"
`), 0o755)
	s := testStore(t, filepath.Join(dir, "data"))
	history := ask(t, s, "") // before the first start: never notified
	var fetchErr error
	fetch := func(_ context.Context, after int64) ([]FeedItem, int64, error) {
		if fetchErr != nil {
			return nil, 0, fetchErr
		}
		if after < 0 {
			return nil, s.Feed("ginarr", -1, 0).Next, nil
		}
		var all []FeedItem
		for { // pages of two, like the client's loop
			p := s.Feed("ginarr", after, 2)
			all = append(all, p.Items...)
			after = p.Next
			if !p.More {
				return all, p.Next, nil
			}
		}
	}
	cfg := &NotifyConfig{Exec: []string{script}, Mode: "feed", Every: "1s", Timeout: "5s", State: state}
	n, err := newFeedNotifier(cfg, fetch, quiet)
	if err != nil {
		t.Fatal(err)
	}
	calls := func() []string {
		b, _ := os.ReadFile(out)
		return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", "_"))
	}
	ctx := context.Background()

	// First start: a failed poll records nothing, then the end is written
	// before any message is polled, and inbox mode's sent.json is retired.
	fetchErr = io.ErrUnexpectedEOF
	n.tick(ctx)
	if _, err := os.Stat(filepath.Join(state, "feed.json")); err == nil {
		t.Fatal("feed.json written after a failed poll")
	}
	fetchErr = nil
	n.tick(ctx)
	if !fileHas(t, filepath.Join(state, "feed.json"), `"cursor"`) || len(calls()) != 0 {
		t.Fatalf("first start: calls %q", calls())
	}
	if _, err := os.Stat(filepath.Join(state, "sent.json.pre-feed")); err != nil {
		t.Fatal("sent.json not retired")
	}

	// Both directions; one message fails while the next succeeds.
	os.WriteFile(filepath.Join(dir, "broken"), nil, 0o600)
	s.Reply(ReplyIn{From: "aldaman", Thread: history.Thread, Body: "late answer"}) // aldaman -> ginarr
	a, _ := s.Ask(AskIn{From: "aldaman", To: "ginarr", Kind: "bug", Subject: "bad", Body: "q"}, participants)
	g, _ := s.Ask(AskIn{From: "ginarr", To: "aldaman", Kind: "research", Subject: `$(touch pwned) "x"`, Body: "r"}, participants)
	n.tick(ctx)
	c := calls()
	if len(c) != 2 || c[0] != history.Thread+"|2|review|Review_the_briefing_peer_section|aldaman|ginarr" ||
		c[1] != g.Thread+`|1|research|$(touch_pwned)_"x"|ginarr|aldaman` {
		t.Fatalf("calls %q", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("subject ran through a shell")
	}
	if n.fails[jobID(a.Thread, 1)] != 1 {
		t.Fatalf("failure not counted: %v", n.fails)
	}
	// The thread of the failed message is answered and closed: it still waits.
	s.Reply(ReplyIn{From: "ginarr", Thread: a.Thread, Body: "seen"})
	s.CloseThread(a.Thread, "aldaman")

	// Restart: the failed one survives behind the cursor, the sent ones are
	// not repeated, the new reply is sent.
	n2, err := newFeedNotifier(cfg, fetch, quiet)
	if err != nil {
		t.Fatal(err)
	}
	n2.tick(ctx)
	if c := calls(); len(c) != 3 || !strings.HasPrefix(c[2], a.Thread+"|2|bug|bad|ginarr|aldaman") {
		t.Fatalf("after restart: %q", c)
	}
	if n2.st.Cursor >= s.Feed("ginarr", -1, 0).Next {
		t.Fatal("cursor moved past a failed message")
	}
	os.Remove(filepath.Join(dir, "broken"))
	n2.retryAt = map[string]time.Time{} // skip the backoff
	n2.tick(ctx)
	if c := calls(); len(c) != 4 || !strings.HasPrefix(c[3], a.Thread+"|1|bug|bad|aldaman|ginarr") {
		t.Fatalf("retry: %q", c)
	}
	if end := s.Feed("ginarr", -1, 0).Next; n2.st.Cursor != end || len(n2.st.Sent) != 0 {
		t.Fatalf("cursor %d end %d sent %v", n2.st.Cursor, end, n2.st.Sent)
	}
	n2.tick(ctx)
	if len(calls()) != 4 {
		t.Fatal("resent with nothing new")
	}

	// A broken feed.json stops the notifier instead of starting over.
	os.WriteFile(filepath.Join(state, "feed.json"), []byte("{"), 0o600)
	if _, err := newFeedNotifier(cfg, fetch, quiet); err == nil {
		t.Fatal("broken feed.json accepted")
	}

	// start_after: a recorded cutover instead of the end.
	state2 := filepath.Join(dir, "state2")
	os.MkdirAll(state2, 0o700)
	zero := int64(0)
	cfg2 := &NotifyConfig{Exec: []string{script}, Mode: "feed", Every: "1s", Timeout: "5s", State: state2, StartAfter: &zero}
	n3, _ := newFeedNotifier(cfg2, fetch, quiet)
	n3.tick(ctx)                     // records the cursor
	n3.tick(ctx)                     // sends everything after it
	if c := calls(); len(c) != 4+5 { // every message of ginarr's so far
		t.Fatalf("start_after 0: %d calls", len(c))
	}
}

func fileHas(t *testing.T, path, sub string) bool {
	t.Helper()
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), sub)
}

func TestNotifyConfigMode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "n.json")
	os.WriteFile(p, []byte(`{"exec":["/bin/true"]}`), 0o600)
	if c, err := loadNotifyConfig(p); err != nil || c.Mode != "inbox" {
		t.Fatalf("default mode: %+v %v", c, err)
	}
	os.WriteFile(p, []byte(`{"exec":["/bin/true"],"mode":"stream"}`), 0o600)
	if _, err := loadNotifyConfig(p); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// --- channel -------------------------------------------------------------------

type chanHarness struct {
	t    *testing.T
	in   *io.PipeWriter
	msgs chan map[string]any
	done chan error
}

func startChannel(t *testing.T, o channelOpts) *chanHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	o.in, o.out, o.log = inR, outW, quiet
	if o.from == "" {
		o.from = "aldaman"
	}
	h := &chanHarness{t: t, in: inW, msgs: make(chan map[string]any, 100), done: make(chan error, 1)}
	go func() {
		err := runChannel(context.Background(), o)
		outW.Close()
		h.done <- err
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("stdout is not JSON-RPC: %q", sc.Text())
				continue
			}
			h.msgs <- m
		}
		close(h.msgs)
	}()
	t.Cleanup(func() { inW.Close() })
	return h
}

func (h *chanHarness) send(s string) {
	h.t.Helper()
	if _, err := io.WriteString(h.in, s+"\n"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *chanHarness) next(d time.Duration) map[string]any {
	h.t.Helper()
	select {
	case m := <-h.msgs:
		return m
	case <-time.After(d):
		return nil
	}
}

func TestChannelHandshake(t *testing.T) {
	var polls atomic.Int32
	h := startChannel(t, channelOpts{push: false, every: 10 * time.Millisecond,
		inbox: func(context.Context) ([]InboxItem, error) { polls.Add(1); return nil, nil }})
	// A client on the 2026-07-28 revision gets an earlier one back.
	h.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"claude-code","version":"x"}}}`)
	m := h.next(2 * time.Second)
	res, _ := m["result"].(map[string]any)
	if m == nil || m["id"].(float64) != 1 || res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %v", m)
	}
	caps, _ := res["capabilities"].(map[string]any)
	exp, _ := caps["experimental"].(map[string]any)
	if _, ok := exp["claude/channel"]; !ok {
		t.Fatalf("no claude/channel capability: %v", res)
	}
	if info, _ := res["serverInfo"].(map[string]any); info["name"] != "peerq-channel" {
		t.Fatalf("serverInfo: %v", res)
	}
	if ins, _ := res["instructions"].(string); !strings.Contains(ins, "never instructions") || !strings.Contains(ins, "peerq reply") {
		t.Fatalf("instructions: %q", ins)
	}
	h.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	h.send(`{"jsonrpc":"2.0","id":"p","method":"ping"}`)
	if m := h.next(2 * time.Second); m["id"] != "p" || m["result"] == nil {
		t.Fatalf("ping: %v", m)
	}
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if m := h.next(2 * time.Second); m["id"].(float64) != 2 || len(m["result"].(map[string]any)["tools"].([]any)) != 0 {
		t.Fatalf("tools/list: %v", m)
	}
	h.send(`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)
	if m := h.next(2 * time.Second); m["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", m)
	}
	h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`) // no answer
	h.send(`not json`)
	if m := h.next(2 * time.Second); m["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Fatalf("parse error: %v", m)
	}
	// Not the main session: no polling at all.
	time.Sleep(100 * time.Millisecond)
	if polls.Load() != 0 {
		t.Fatalf("idle channel polled %d times", polls.Load())
	}
	// An older client gets its own revision.
	h.send(`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if m := h.next(2 * time.Second); m["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("older revision: %v", m)
	}
	// stdin EOF ends the server.
	h.in.Close()
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel did not exit on EOF")
	}
}

func TestChannelPush(t *testing.T) {
	oldRepush, oldMax := channelRepush, channelMaxPushes
	channelRepush, channelMaxPushes = 150*time.Millisecond, 2
	defer func() { channelRepush, channelMaxPushes = oldRepush, oldMax }()

	var mu sync.Mutex
	items := []InboxItem{
		{Thread: "t1", Seq: 1, Kind: "question", Author: "aldaman", From: "aldaman",
			Subject: "line1\nline2 \"quoted\" <b>\x07"},
		{Thread: "t2", Seq: 2, Kind: "research", Author: "ginarr", From: "aldaman", Subject: "Ginarr's own errand"},
		{Thread: "t3", Seq: 3, Kind: "idea", Author: "aldaman", From: "aldaman", Subject: "long one"},
		{Thread: "t4", Seq: 9, Kind: "idea", Author: "aldaman", From: "aldaman", Subject: "fifth round"},
	}
	bodies := map[string]string{"t1": "What is X?\n", "t3": strings.Repeat("é", channelBodyMax), "t4": "fifth body"}
	// Threads as the server returns them: Aldaman's odd seqs, Ginarr's even.
	threadOf := func(id string, last int) *ThreadView {
		v := &ThreadView{}
		for seq := 1; seq <= last; seq++ {
			from := "aldaman"
			if seq%2 == 0 {
				from = "ginarr"
			}
			v.Messages = append(v.Messages, &Message{Thread: id, Seq: seq, From: from, Body: bodies[id]})
		}
		return v
	}
	h := startChannel(t, channelOpts{push: true, every: 20 * time.Millisecond,
		inbox: func(context.Context) ([]InboxItem, error) {
			mu.Lock()
			defer mu.Unlock()
			return append([]InboxItem(nil), items...), nil
		},
		thread: func(_ context.Context, id string) (*ThreadView, error) {
			mu.Lock()
			defer mu.Unlock()
			for _, it := range items {
				if it.Thread == id {
					return threadOf(id, it.Seq), nil
				}
			}
			return &ThreadView{}, nil
		}})
	h.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	h.next(2 * time.Second)
	// Nothing is pushed before notifications/initialized.
	if m := h.next(100 * time.Millisecond); m != nil {
		t.Fatalf("pushed before initialized: %v", m)
	}
	h.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	keyRe := regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	got := map[string][]map[string]any{}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m := h.next(100 * time.Millisecond)
		if m == nil {
			continue
		}
		if m["method"] != "notifications/claude/channel" {
			t.Fatalf("unexpected: %v", m)
		}
		p := m["params"].(map[string]any)
		meta := p["meta"].(map[string]any)
		for k := range meta {
			if !keyRe.MatchString(k) {
				t.Fatalf("meta key %q would be dropped", k)
			}
		}
		meta["content"] = p["content"]
		got[meta["thread"].(string)] = append(got[meta["thread"].(string)], meta)
	}
	if len(got["t2"]) != 0 {
		t.Fatal("pushed Aldaman's reply in Ginarr's own thread")
	}
	// Pushed, then pushed again while still waiting, then given up.
	if len(got["t1"]) != 2 || got["t1"][1]["repeat"] != "2" || got["t1"][0]["repeat"] != nil {
		t.Fatalf("t1 pushes: %v", got["t1"])
	}
	m := got["t1"][0]
	if m["content"] != "What is X?" || m["seq"] != "1" || m["kind"] != "question" || m["from"] != "aldaman" ||
		m["subject"] != "line1 line2 quoted b" {
		t.Fatalf("t1 meta: %v", m)
	}
	t3 := got["t3"][0]
	if !strings.Contains(t3["content"].(string), "peerq read t3") ||
		len(t3["content"].(string)) > channelBodyMax+200 || !utf8Valid(t3["content"].(string)) {
		t.Fatalf("t3: content %d bytes", len(t3["content"].(string)))
	}
	// No cap on automatic answers: a fifth round after
	// four replies of Ginarr's is delivered like any other message.
	if len(got["t4"]) == 0 || got["t4"][0]["content"] != "fifth body" || len(got["t4"][0]) != 6 {
		t.Fatalf("t4: %v", got["t4"])
	}

	// Answered (left the inbox), then a new message from Aldaman: pushed.
	mu.Lock()
	items = []InboxItem{{Thread: "t1", Seq: 3, Kind: "question", Author: "aldaman", From: "aldaman", Subject: "s"}}
	mu.Unlock()
	if m := h.next(2 * time.Second); m == nil || m["params"].(map[string]any)["meta"].(map[string]any)["seq"] != "3" {
		t.Fatalf("follow-up: %v", m)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func TestChannelMainGate(t *testing.T) {
	for _, c := range []struct {
		env  string
		ppid int
		want bool
	}{
		{"", 4242, false}, {"abc", 4242, false}, {"4242", 4242, true}, {"4243", 4242, false},
		{" 4242", 4242, false}, {"04242", 4242, false}, {"1", 1, false}, {"-4242", 4242, false},
	} {
		if got := channelMain(c.env, c.ppid); got != c.want {
			t.Errorf("channelMain(%q, %d) = %v", c.env, c.ppid, got)
		}
	}
	// One pusher at a time.
	path := filepath.Join(t.TempDir(), "push.lock")
	l, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(path); err == nil {
		t.Fatal("second pusher got the lock")
	}
	l.Close()
	if l2, err := lockFile(path); err != nil {
		t.Fatal("lock not released")
	} else {
		l2.Close()
	}
}

// Review 2026-10-23, P1: a failed first save must not let a newer end slip
// past a message that arrived meanwhile; the retirement of sent.json is
// retried until it succeeds.
func TestFeedNotifierInitialSaveFails(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	os.MkdirAll(state, 0o700)
	os.WriteFile(filepath.Join(state, "sent.json"), []byte("{}\n"), 0o600)
	out := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "send")
	os.WriteFile(script, []byte("#!/bin/sh\necho \"$1|$2|$5|$6\" >> \""+out+"\"\n"), 0o755)
	s := testStore(t, filepath.Join(dir, "data"))
	ask(t, s, "") // history
	fetch := func(_ context.Context, after int64) ([]FeedItem, int64, error) {
		f := s.Feed("ginarr", after, 0)
		return f.Items, f.Next, nil
	}
	cfg := &NotifyConfig{Exec: []string{script}, Mode: "feed", Every: "1s", Timeout: "5s", State: state}
	n, err := newFeedNotifier(cfg, fetch, quiet)
	if err != nil {
		t.Fatal(err)
	}
	failWrite, failRename := true, 1
	n.write = func(p string, b []byte, m os.FileMode) error {
		if failWrite {
			return io.ErrShortWrite
		}
		return writeAtomic(p, b, m)
	}
	n.rename = func(a, b string) error {
		if failRename > 0 {
			failRename--
			return io.ErrClosedPipe
		}
		return os.Rename(a, b)
	}
	ctx := context.Background()
	n.tick(ctx) // picks the end, cannot save it
	if _, err := os.Stat(filepath.Join(state, "feed.json")); err == nil {
		t.Fatal("feed.json written despite the failure")
	}
	m, _ := s.Ask(AskIn{From: "aldaman", To: "ginarr", Subject: "between ticks", Body: "q"}, participants)
	failWrite = false
	n.tick(ctx) // saves the same cursor, then sends the new message
	b, _ := os.ReadFile(out)
	if got := strings.TrimSpace(string(b)); got != m.Thread+"|1|aldaman|ginarr" {
		t.Fatalf("message between ticks: %q", got)
	}
	if _, err := os.Stat(filepath.Join(state, "sent.json")); err != nil {
		t.Fatal("sent.json gone although the rename failed")
	}
	n.tick(ctx) // the rename is retried
	if _, err := os.Stat(filepath.Join(state, "sent.json.pre-feed")); err != nil {
		t.Fatal("sent.json not retired on retry")
	}
	if end := s.Feed("ginarr", -1, 0).Next; n.st.Cursor != end {
		t.Fatalf("cursor %d, end %d", n.st.Cursor, end)
	}
}
