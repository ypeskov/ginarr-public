package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// NotifyConfig drives `peerq notify` for the participant whose token it holds.
//
// Mode "inbox" (the default) is a reminder, not an event stream: it polls the
// inbox and runs Exec once per message waiting there in a thread the other
// side (From) opened; thread, seq, kind, subject and sender are appended.
//
// Mode "feed" follows GET /api/feed and runs Exec once per message the
// participant sent or received, in both directions; thread, seq, kind,
// subject, sender and recipient are appended. A first start begins at the
// current end of the journal.
type NotifyConfig struct {
	// Command and leading arguments; the message's fields are appended as
	// separate arguments, never through a shell.
	Exec    []string `json:"exec"`
	Mode    string   `json:"mode"`    // inbox (default) or feed
	From    string   `json:"from"`    // inbox mode: whose threads count; default aldaman
	Every   string   `json:"every"`   // poll interval; default 30s
	Timeout string   `json:"timeout"` // per command run; default 30s
	State   string   `json:"state"`   // sent.json / feed.json and notify.lock; default ~/.local/share/peerq-notify
	// Feed mode, first start only (no feed.json yet): the cursor to start
	// after, e.g. a recorded cutover point; unset means the current end.
	StartAfter *int64 `json:"start_after,omitempty"`
}

type notifier struct {
	cfg     NotifyConfig
	every   time.Duration
	timeout time.Duration
	path    string               // sent.json
	sent    map[string]time.Time // thread#seq -> when the command succeeded
	fails   map[string]int
	retryAt map[string]time.Time
	inbox   func(context.Context) ([]InboxItem, error)
	log     *slog.Logger
	dirty   bool // a save failed; retried on every tick until it succeeds
}

func loadNotifyConfig(path string) (*NotifyConfig, error) {
	c := &NotifyConfig{Mode: "inbox", From: "aldaman", Every: "30s", Timeout: "30s", State: "~/.local/share/peerq-notify"}
	if err := loadJSON(path, c); err != nil {
		return nil, err
	}
	if c.Mode != "inbox" && c.Mode != "feed" {
		return nil, fmt.Errorf("%s: mode %q: inbox or feed", path, c.Mode)
	}
	if len(c.Exec) == 0 || c.Exec[0] == "" {
		return nil, fmt.Errorf("%s: exec is required", path)
	}
	c.Exec[0] = expandHome(c.Exec[0])
	c.State = expandHome(c.State)
	return c, nil
}

func notifyTimes(cfg *NotifyConfig) (every, timeout time.Duration, err error) {
	every, err = time.ParseDuration(cfg.Every)
	if err != nil || every < time.Second {
		return 0, 0, fmt.Errorf("every %q: need a duration of at least 1s", cfg.Every)
	}
	timeout, err = time.ParseDuration(cfg.Timeout)
	if err != nil || timeout <= 0 {
		return 0, 0, fmt.Errorf("timeout %q: need a positive duration", cfg.Timeout)
	}
	return every, timeout, nil
}

func newNotifier(cfg *NotifyConfig, inbox func(context.Context) ([]InboxItem, error), log *slog.Logger) (*notifier, error) {
	every, timeout, err := notifyTimes(cfg)
	if err != nil {
		return nil, err
	}
	n := &notifier{cfg: *cfg, every: every, timeout: timeout, path: filepath.Join(cfg.State, "sent.json"),
		sent: map[string]time.Time{}, fails: map[string]int{}, retryAt: map[string]time.Time{}, inbox: inbox, log: log}
	b, err := os.ReadFile(n.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// A file that does not parse stops the notifier rather than
		// re-sending everything still waiting.
		if err := json.Unmarshal(b, &n.sent); err != nil {
			return nil, fmt.Errorf("%s: %w", n.path, err)
		}
	}
	return n, nil
}

func (n *notifier) save() {
	b, err := json.MarshalIndent(n.sent, "", " ")
	if err == nil {
		err = writeAtomic(n.path, append(b, '\n'), 0o600)
	}
	n.dirty = err != nil
	if err != nil {
		n.log.Error("save", "err", err)
	}
}

// tick runs one serial poll, send and record pass. Only a complete, successful
// inbox snapshot prunes sent: a failed poll is not a disappearance.
func (n *notifier) tick(ctx context.Context) {
	if n.dirty {
		n.save()
	}
	items, err := n.inbox(ctx)
	if err != nil {
		n.log.Warn("inbox", "err", err)
		return
	}
	live := map[string]bool{}
	for _, it := range items {
		if it.Author != n.cfg.From || it.From != n.cfg.From {
			continue
		}
		key := jobID(it.Thread, it.Seq)
		live[key] = true
		if _, done := n.sent[key]; done || time.Now().Before(n.retryAt[key]) {
			continue
		}
		if err := n.run(ctx, it); err != nil {
			if ctx.Err() != nil {
				return
			}
			n.fails[key]++
			n.retryAt[key] = time.Now().Add(backoff(n.fails[key]))
			n.log.Warn("notify failed", "item", key, "attempt", n.fails[key], "err", err)
			continue // one failing item does not hold up the others
		}
		n.sent[key] = time.Now().UTC()
		delete(n.fails, key)
		delete(n.retryAt, key)
		n.save()
		n.log.Info("notified", "item", key)
	}
	pruned := false
	for key := range n.sent {
		if !live[key] {
			delete(n.sent, key)
			pruned = true
		}
	}
	for key := range n.fails {
		if !live[key] {
			delete(n.fails, key)
			delete(n.retryAt, key)
		}
	}
	if pruned {
		n.save()
	}
}

func (n *notifier) run(ctx context.Context, it InboxItem) error {
	return runExec(ctx, n.cfg.Exec, n.timeout, it.Thread, strconv.Itoa(it.Seq), it.Kind, it.Subject, it.From)
}

// runExec runs the configured command with fields appended as argv.
func runExec(ctx context.Context, execv []string, timeout time.Duration, fields ...string) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append(append([]string{}, execv[1:]...), fields...)
	cmd := exec.CommandContext(rctx, execv[0], args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

func runNotify(ctx context.Context, cfg *NotifyConfig, cc *ClientConfig, log *slog.Logger) error {
	if err := os.MkdirAll(cfg.State, 0o700); err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(cfg.State, "notify.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	if cfg.Mode == "feed" {
		return runFeedNotify(ctx, cfg, newAPIClient(cc), log)
	}
	inbox := func(ctx context.Context) ([]InboxItem, error) {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		raw, err := callTool(cctx, cc, "inbox", nil)
		if err != nil {
			return nil, err
		}
		var out inboxOut
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out.Items, nil
	}
	n, err := newNotifier(cfg, inbox, log)
	if err != nil {
		return err
	}
	log.Info("notifying", "from", cfg.From, "every", n.every, "state", cfg.State)
	t := time.NewTicker(n.every)
	defer t.Stop()
	for {
		n.tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// --- feed mode ------------------------------------------------------------------

// feedState is feed.json: the cursor up to which every message has been
// handled, and the messages after it whose command already succeeded (they
// wait behind one that is still failing).
type feedState struct {
	Cursor int64                `json:"cursor"`
	Sent   map[string]time.Time `json:"sent"` // thread#seq -> when the command succeeded
}

type feedNotifier struct {
	cfg     NotifyConfig
	timeout time.Duration
	path    string // feed.json
	st      feedState
	fresh   bool // no feed.json yet: start at the current end
	chosen  bool // fresh: the starting cursor is picked (in st.Cursor) and only needs saving
	retire  bool // inbox mode's sent.json still has to be renamed
	fails   map[string]int
	retryAt map[string]time.Time
	// fetch returns every item after the cursor (all pages) and the end;
	// after < 0 asks for the end only.
	fetch func(ctx context.Context, after int64) ([]FeedItem, int64, error)
	log   *slog.Logger
	dirty bool
	// write and rename are the file operations, replaceable in tests.
	write  func(path string, data []byte, mode os.FileMode) error
	rename func(from, to string) error
}

func newFeedNotifier(cfg *NotifyConfig, fetch func(context.Context, int64) ([]FeedItem, int64, error), log *slog.Logger) (*feedNotifier, error) {
	_, timeout, err := notifyTimes(cfg)
	if err != nil {
		return nil, err
	}
	n := &feedNotifier{cfg: *cfg, timeout: timeout, path: filepath.Join(cfg.State, "feed.json"),
		st: feedState{Sent: map[string]time.Time{}}, fails: map[string]int{}, retryAt: map[string]time.Time{},
		fetch: fetch, log: log, write: writeAtomic, rename: os.Rename}
	b, err := os.ReadFile(n.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		n.fresh, n.retire = true, true
	case err != nil:
		return nil, err
	default:
		// A file that does not parse stops the notifier rather than
		// starting over and re-sending or skipping messages.
		if err := json.Unmarshal(b, &n.st); err != nil {
			return nil, fmt.Errorf("%s: %w", n.path, err)
		}
		if n.st.Sent == nil {
			n.st.Sent = map[string]time.Time{}
		}
		// A crash after feed.json but before the rename leaves sent.json.
		_, err := os.Stat(filepath.Join(cfg.State, "sent.json"))
		n.retire = err == nil
	}
	return n, nil
}

// retireInbox renames inbox mode's sent.json at the switch to feed mode. It
// is a cutover, not a transfer: the feed starts after the cutover cursor, so
// an inbox-mode message that never got its line before the switch is not
// sent now (set start_after to an earlier cursor to cover it). Retried on
// every tick until the rename succeeds; inbox mode never reads the new name.
func (n *feedNotifier) retireInbox() {
	old := filepath.Join(n.cfg.State, "sent.json")
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
		n.retire = false
		return
	}
	if err := n.rename(old, old+".pre-feed"); err != nil {
		n.log.Warn("retire sent.json", "err", err)
		return
	}
	n.retire = false
	n.log.Info("inbox mode's sent.json retired", "now", old+".pre-feed", "cursor", n.st.Cursor)
}

func (n *feedNotifier) save() {
	b, err := json.MarshalIndent(n.st, "", " ")
	if err == nil {
		err = n.write(n.path, append(b, '\n'), 0o600)
	}
	n.dirty = err != nil
	if err != nil {
		n.log.Error("save", "err", err)
	}
}

// tick runs one serial fetch, send and record pass. The cursor moves only over
// messages whose command succeeded, so a crash or a failing command never
// skips one; a message that fails waits with a backoff and holds the cursor,
// while the messages after it are still sent and remembered in Sent.
func (n *feedNotifier) tick(ctx context.Context) {
	if n.dirty {
		n.save()
	}
	if n.fresh {
		// The starting cursor is picked once and written before the first
		// poll for messages; a failed write retries that same cursor, never a
		// newer end, so a message arriving meanwhile is not skipped.
		if !n.chosen {
			start := int64(0)
			if n.cfg.StartAfter != nil && *n.cfg.StartAfter >= 0 {
				start = *n.cfg.StartAfter
			} else {
				_, end, err := n.fetch(ctx, -1)
				if err != nil {
					n.log.Warn("feed", "err", err)
					return
				}
				start = end
			}
			n.st.Cursor, n.chosen = start, true
			n.save()
		}
		if n.dirty {
			return
		}
		n.fresh = false
		n.log.Info("feed starts", "after", n.st.Cursor)
	}
	if n.retire {
		n.retireInbox()
	}
	items, end, err := n.fetch(ctx, n.st.Cursor)
	if err != nil {
		n.log.Warn("feed", "err", err)
		return
	}
	live := map[string]bool{}
	for _, it := range items {
		key := jobID(it.Thread, it.Seq)
		live[key] = true
		if _, done := n.st.Sent[key]; done || time.Now().Before(n.retryAt[key]) {
			continue
		}
		err := runExec(ctx, n.cfg.Exec, n.timeout, it.Thread, strconv.Itoa(it.Seq), it.Kind, it.Subject, it.From, it.To)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			n.fails[key]++
			n.retryAt[key] = time.Now().Add(backoff(n.fails[key]))
			n.log.Warn("notify failed", "item", key, "attempt", n.fails[key], "err", err)
			continue
		}
		n.st.Sent[key] = time.Now().UTC()
		delete(n.fails, key)
		delete(n.retryAt, key)
		n.save()
		n.log.Info("notified", "item", key, "from", it.From, "to", it.To)
	}
	cursor, blocked := n.st.Cursor, false
	for _, it := range items {
		key := jobID(it.Thread, it.Seq)
		if _, done := n.st.Sent[key]; !done {
			blocked = true
			break
		}
		cursor = it.Cursor
		delete(n.st.Sent, key)
	}
	if !blocked {
		if end < cursor { // the server's journal is shorter: a new data dir
			n.log.Warn("feed end is behind the cursor; following the server", "cursor", cursor, "end", end)
		}
		cursor = end
	}
	for key := range n.fails {
		if !live[key] {
			delete(n.fails, key)
			delete(n.retryAt, key)
		}
	}
	if cursor != n.st.Cursor {
		n.st.Cursor = cursor
		n.save()
	}
}

func runFeedNotify(ctx context.Context, cfg *NotifyConfig, api *apiClient, log *slog.Logger) error {
	fetch := func(ctx context.Context, after int64) ([]FeedItem, int64, error) {
		var all []FeedItem
		q := "end"
		if after >= 0 {
			q = strconv.FormatInt(after, 10)
		}
		for {
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			var out FeedOut
			_, err := api.get(cctx, "/api/feed?after="+q, &out)
			cancel()
			if err != nil {
				return nil, 0, err
			}
			all = append(all, out.Items...)
			if !out.More {
				return all, out.Next, nil
			}
			q = strconv.FormatInt(out.Next, 10)
		}
	}
	n, err := newFeedNotifier(cfg, fetch, log)
	if err != nil {
		return err
	}
	every, _, _ := notifyTimes(cfg)
	log.Info("notifying", "mode", "feed", "every", every, "state", cfg.State, "cursor", n.st.Cursor, "fresh", n.fresh)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		n.tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
