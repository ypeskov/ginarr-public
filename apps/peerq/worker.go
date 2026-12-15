package main

// The worker runs under the participant's own Unix user. It claims jobs from
// the server and starts that participant's agent (Codex) for each one. The
// agent answers through the peer-queue MCP tool `reply`; the worker never
// writes the history itself.

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type WorkerConfig struct {
	Codex   string   `json:"codex"`
	Workdir string   `json:"workdir"`
	State   string   `json:"state"`
	Timeout string   `json:"timeout"`
	MCPName string   `json:"mcp_name"`
	Args    []string `json:"args"`        // new session: codex <args...> -
	Resume  []string `json:"resume_args"` // follow-up: codex <resume_args...> <session> -
	Env     []string `json:"env"`         // extra KEY=VALUE pairs for the agent
	// CodexHome is the queue's own CODEX_HOME with its own login, so the
	// worker never shares auth.json with the interactive chat (roadmap
	// peerq-v2, stage A). Empty means the agent's default home.
	CodexHome string `json:"codex_home"`
	// Homes is the pool (stage C′): one slot per CODEX_HOME, each with its
	// own login and session map, one agent at a time each. The first is the
	// primary: it inherits threads begun before the pool. Empty: codex_home.
	Homes []string `json:"homes"`
	// DrainHomes are leaving the pool: their slots finish the threads bound
	// to them and take no new ones. Remove a home from here once status
	// shows none of its threads waiting.
	DrainHomes []string `json:"drain_homes"`
	// Used when the message does not name a model or effort.
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Kinds makes this worker an executor that claims only these kinds; the
	// image executor has ["image"] (docs/peerq.md, "Images"). Empty: the
	// regular worker, every kind but image.
	Kinds []string `json:"kinds"`
	// ImageArgs start a fresh Codex session for an image job: codex
	// <image_args...> -. No MCP servers, no resume. ImageEffort is the
	// effort when the message names none; MaxImageBytes bounds the file.
	ImageArgs     []string `json:"image_args"`
	ImageEffort   string   `json:"image_effort"`
	MaxImageBytes int64    `json:"max_image_bytes"`
}

// imagePolicy: the tool reduction for image runs Aldaman checked against
// `codex features list` on 0.163.0 (2026-10-24): no shell, apps, agents,
// memories, hooks, browser, computer use, local image viewer or web search;
// image generation on. Feature resolution only, not a proven tool list: the
// OS isolation of the image executor's unit is the boundary, since the
// image tool itself can read local files (referenced_image_paths). The code
// mode wrapper stays: image_gen is called through it.
var imagePolicy = []string{
	"exec", "--json", "--skip-git-repo-check",
	"-c", `sandbox_mode="read-only"`,
	"-c", `approval_policy="never"`,
	"-c", "features.shell_tool=false",
	"-c", "features.image_generation=true",
	"-c", "features.apps=false",
	"-c", "features.multi_agent=false",
	"-c", "features.memories=false",
	"-c", "features.hooks=false",
	"-c", "features.browser_use=false",
	"-c", "features.computer_use=false",
	"-c", "tools.view_image=false",
	"-c", `web_search="disabled"`,
}

var codexPolicy = []string{
	"-c", `sandbox_mode="read-only"`,
	"-c", `approval_policy="never"`,
	"-c", `mcp_servers.peerq.tools.read.approval_mode="approve"`,
	"-c", `mcp_servers.peerq.tools.reply.approval_mode="approve"`,
	// Live web search runs on the model side; the shell keeps no network.
	"-c", `web_search="live"`,
	// ChatGPT account connectors (Gmail, Drive, Sites...) are on by default;
	// the queue agent gets peerq read/reply only (stage A probe, 2026-10-22).
	"-c", `features.apps=false`,
}

func loadWorkerConfig(path string) (*WorkerConfig, error) {
	c := &WorkerConfig{
		Codex:   "~/.local/bin/codex",
		Workdir: "~/peerq-work",
		State:   "~/.local/share/peerq-worker",
		Timeout: "20m",
		MCPName: "peerq",
		// `exec resume` has no --sandbox flag, so both set it through -c.
		// MCP tool calls need approval by default and approval_policy=never
		// rejects them, so read and reply of this server are pre-approved
		// (Aldaman's self-test, 2026-10-21).
		Args:   append([]string{"exec", "--json", "--skip-git-repo-check"}, codexPolicy...),
		Resume: append([]string{"exec", "resume", "--json", "--skip-git-repo-check"}, codexPolicy...),
		Model:  "gpt-6.1-sol",
		Effort: "medium",

		ImageArgs:     slices.Clone(imagePolicy), // a copy: Unmarshal reuses a slice's array
		ImageEffort:   "low",
		MaxImageBytes: 10 << 20,
	}
	if err := loadJSON(path, c); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	c.Codex, c.Workdir, c.State = expandHome(c.Codex), expandHome(c.Workdir), expandHome(c.State)
	c.CodexHome = expandHome(c.CodexHome)
	for i, h := range c.Homes {
		c.Homes[i] = expandHome(h)
	}
	for i, h := range c.DrainHomes {
		c.DrainHomes[i] = expandHome(h)
	}
	if n := len(c.Homes) + len(c.DrainHomes); n > maxHomes {
		return nil, fmt.Errorf("homes: %d, at most %d", n, maxHomes)
	}
	if len(c.DrainHomes) > 0 && len(c.Homes) == 0 {
		return nil, fmt.Errorf("drain_homes needs homes")
	}
	if err := checkKinds(c.Kinds); err != nil {
		return nil, fmt.Errorf("kinds: %w", err)
	}
	if len(c.Kinds) > 0 && len(c.Homes) == 0 {
		// An executor always claims as a home, so its auth holds never land
		// on the regular worker's home-less key.
		if c.CodexHome == "" {
			return nil, fmt.Errorf("kinds needs codex_home or homes")
		}
		c.Homes = []string{c.CodexHome}
	}
	return c, nil
}

// maxHomes is a configuration cap, not a measured capacity (roadmap peerq-v2).
const maxHomes = 6

// homeID names a CODEX_HOME on the server: its base name without the dot.
func homeID(path string) string {
	if path == "" {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(path), ".")
}

// worker is one slot: one CODEX_HOME, one agent at a time.
type worker struct {
	cfg       *WorkerConfig
	cli       *apiClient
	timeout   time.Duration
	log       *slog.Logger
	home      string // id sent with claims; empty without a pool
	codexHome string // empty: cfg.CodexHome
	state     string // where sessions.json lives; empty: cfg.State
	primary   bool
	drain     bool
	smu       sync.Mutex // sessions.json read-modify-write; never held while an agent runs
}

func runWorker(ctx context.Context, cfg *WorkerConfig, cc *ClientConfig, log *slog.Logger) error {
	d, err := time.ParseDuration(cfg.Timeout)
	if err != nil {
		return fmt.Errorf("timeout: %w", err)
	}
	for _, dir := range []string{cfg.Workdir, filepath.Join(cfg.State, "runs")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	// One worker per state dir: two would resume the same Codex sessions.
	lock, err := lockDir(cfg.State)
	if err != nil {
		return err
	}
	defer lock.Close()
	slots, locks, err := makeSlots(cfg, newAPIClient(cc), d, log)
	if err != nil {
		return err
	}
	if slices.Contains(cfg.Kinds, kindImage) {
		// Leftovers of a run the previous process did not finish: job dirs
		// with reference images, and session material in the homes.
		if err := os.RemoveAll(filepath.Join(cfg.State, "jobs")); err != nil {
			log.Warn("remove leftover job dirs", "err", err)
		}
		for _, w := range slots {
			err := checkImageHome(w.codexHome, cfg.Workdir)
			if err == nil {
				err = cleanImageHome(w.codexHome)
			}
			if err != nil {
				for _, l := range locks {
					l.Close()
				}
				return err
			}
		}
	}
	defer func() {
		for _, l := range locks {
			l.Close()
		}
	}()
	info := WorkerInfo{Model: cfg.Model, Effort: cfg.Effort, Version: version, Kinds: cfg.Kinds}
	if len(cfg.Kinds) == 1 && cfg.Kinds[0] == kindImage {
		info.Effort = cfg.ImageEffort
	}
	if len(cfg.Homes) == 0 {
		info.Home = cmp.Or(cfg.CodexHome, "default")
	}
	for _, w := range slots {
		if w.home != "" {
			info.Homes = append(info.Homes, w.home)
		}
	}
	log.Info("worker started", "server", cc.URL, "home", info.Home, "homes", info.Homes)
	// hello clears auth holds: the owner restarts the worker after a new login.
	for backoff := time.Second; ; backoff = min(backoff*2, time.Minute) {
		if _, err := slots[0].cli.post(ctx, "/api/hello", info, nil); err == nil {
			break
		} else if ctx.Err() != nil {
			return nil
		} else {
			log.Warn("hello failed", "err", err, "retry_in", backoff)
		}
		sleep(ctx, backoff)
	}
	var wg sync.WaitGroup
	for _, w := range slots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx, info)
		}()
	}
	wg.Wait()
	return nil
}

// makeSlots builds one slot per home that has a login. A home without one
// is left out with an error in the log, so one broken login does not stop
// the others; with none left the worker refuses to start. Each slot holds a
// flock in its CODEX_HOME for the worker's lifetime: one agent per home, also
// across workers with different state dirs.
func makeSlots(cfg *WorkerConfig, cli *apiClient, timeout time.Duration, log *slog.Logger) ([]*worker, []*os.File, error) {
	if len(cfg.Homes) == 0 {
		// Back from a pool: the session maps live per home now, and threads
		// are bound to homes; keep homes: [<home 1>] instead.
		if _, err := os.Stat(filepath.Join(cfg.State, "homes")); err == nil {
			return nil, nil, fmt.Errorf("%s has per-home state from a pool; set homes to keep at least the first home", cfg.State)
		}
		if cfg.CodexHome != "" {
			// Without a login every job would fail; refuse to claim any.
			if _, err := os.Stat(filepath.Join(cfg.CodexHome, "auth.json")); err != nil {
				return nil, nil, fmt.Errorf("codex_home %s has no login (run codex login --device-auth with CODEX_HOME set): %w", cfg.CodexHome, err)
			}
		}
		return []*worker{{cfg: cfg, cli: cli, timeout: timeout, log: log}}, nil, nil
	}
	var (
		slots []*worker
		locks []*os.File
	)
	fail := func(err error) ([]*worker, []*os.File, error) {
		for _, l := range locks {
			l.Close()
		}
		return nil, nil, err
	}
	seen, real := map[string]bool{}, map[string]string{}
	all := append(append([]string{}, cfg.Homes...), cfg.DrainHomes...)
	for i, h := range all {
		id := homeID(h)
		if seen[id] {
			return fail(fmt.Errorf("homes: %s twice", id))
		}
		seen[id] = true
		if _, err := os.Stat(filepath.Join(h, "auth.json")); err != nil {
			log.Error("home has no login; not started", "home", h, "err", err)
			continue
		}
		rp, err := filepath.EvalSymlinks(h)
		if err != nil {
			return fail(err)
		}
		if other, dup := real[rp]; dup {
			return fail(fmt.Errorf("homes: %s and %s are the same directory", other, h))
		}
		real[rp] = h
		lock, err := lockFile(filepath.Join(rp, "peerq-worker.lock"))
		if err != nil {
			return fail(fmt.Errorf("home %s: %w", h, err))
		}
		locks = append(locks, lock)
		state := filepath.Join(cfg.State, "homes", id)
		if err := os.MkdirAll(state, 0o700); err != nil {
			return fail(err)
		}
		if i == 0 {
			// The single-home map belongs to the primary home (stage A used it).
			old, cur := filepath.Join(cfg.State, "sessions.json"), filepath.Join(state, "sessions.json")
			if _, err := os.Stat(cur); errors.Is(err, os.ErrNotExist) {
				if err := os.Rename(old, cur); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fail(err)
				}
			}
		}
		slots = append(slots, &worker{cfg: cfg, cli: cli, timeout: timeout, log: log.With("home", id),
			home: id, codexHome: h, state: state, primary: i == 0, drain: i >= len(cfg.Homes)})
	}
	if len(slots) == 0 {
		return fail(fmt.Errorf("no home in %v has a login", all))
	}
	return slots, locks, nil
}

// loop claims and runs jobs for this slot's home until ctx ends.
func (w *worker) loop(ctx context.Context, info WorkerInfo) {
	path := "/api/claim?timeout=50s"
	if w.home != "" {
		path += "&home=" + urlq(w.home)
		if w.primary {
			path += "&primary=1"
		}
		if w.drain {
			path += "&drain=1"
		}
	}
	backoff := time.Second
	for ctx.Err() == nil {
		var j Job
		ok, err := w.cli.post(ctx, path, info, &j) // info again: the server may have restarted
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.log.Warn("claim failed", "err", err, "retry_in", backoff)
			sleep(ctx, backoff)
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = time.Second
		if ok {
			w.handle(ctx, &j)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (w *worker) handle(ctx context.Context, j *Job) {
	attempt := j.Attempt // Claim returns the attempt being started, counted from 1
	log := w.log.With("job", j.ID, "attempt", attempt, "run", j.Run)
	log.Info("job claimed", "kind", j.Kind)
	var out outcome
	if j.Kind == kindImage {
		out = w.runImage(ctx, j, attempt, log)
	} else {
		out = w.runAgent(ctx, j, attempt, log)
	}
	if out.class == classResume {
		// Before the report: a lost finish must not leave the broken session in place.
		if err := w.forgetSession(j.Thread); err != nil {
			log.Error("forget broken session", "err", err)
		}
	}

	// Always report, after the agent has exited: that releases the thread.
	// The server ignores the class when the reply already settled the job.
	req := finishReq{Job: j.ID, Run: j.Run, Attempt: attempt, Class: out.class, Reason: out.reason,
		RetryAfter: int(out.retryAfter / time.Second)}
	var after Job
	for try := 0; ; try++ {
		_, err := w.cli.post(context.Background(), "/api/finish", req, &after)
		if err == nil {
			break
		}
		if try == 4 { // the lease frees the thread in the end
			log.Error("finish failed", "err", err)
			return
		}
		sleep(ctx, time.Duration(try+1)*2*time.Second)
	}
	if after.State == jobSucceeded {
		log.Info("job answered")
	} else {
		log.Warn("job not answered", "class", out.class, "reason", out.reason, "state", after.State)
	}
}

func (w *worker) prompt(j *Job, attempt int) string {
	return fmt.Sprintf(`You were started by peer-queue for one job.

Thread: %[1]s
Message to answer: seq %[2]d
Attempt: %[3]d

1. Call the %[4]s tool "read" with thread=%[1]q to see the conversation.
2. Do what message %[2]d asks, within your own rules.
3. Answer exactly once with the %[4]s tool "reply": thread=%[1]q, in_reply_to=%[2]d,
   request_id=%[5]q, body=<your answer>.
   If reply says the message was already answered, stop: the job is done.
If you cannot do the task, still reply and say why. The history keeps what
you send; it is never edited. Do not write files for this job.`,
		j.Thread, j.Seq, attempt, w.cfg.MCPName, j.ID)
}

type outcome struct {
	class, reason string
	retryAfter    time.Duration
}

// leaseMargin is the part of a lease kept for stopping the agent and
// reporting; minRun is the least worth starting an agent for.
const (
	leaseMargin = 3 * time.Minute
	minRun      = time.Minute
)

// runTimeout keeps the agent inside its lease, with room to stop it and
// report, so a run never outlives the server's idea of it. ok is false when
// the lease is too short for that: the agent is not started at all.
func (w *worker) runTimeout(j *Job) (d time.Duration, ok bool) {
	d = w.timeout
	if j.LeaseUntil.IsZero() {
		return d, true
	}
	d = min(d, time.Until(j.LeaseUntil)-leaseMargin)
	return d, d >= min(minRun, w.timeout)
}

func (w *worker) runAgent(ctx context.Context, j *Job, attempt int, log *slog.Logger) outcome {
	timeout, ok := w.runTimeout(j)
	if !ok {
		return outcome{class: classTransient, reason: fmt.Sprintf("lease leaves %s to run, under %s", timeout.Round(time.Second), minRun)}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	mcpArgs := []string{
		"-c", fmt.Sprintf("mcp_servers.%s.url=%q", w.cfg.MCPName, strings.TrimRight(w.cli.cfg.URL, "/")+"/mcp"),
		"-c", fmt.Sprintf("mcp_servers.%s.bearer_token_env_var=%q", w.cfg.MCPName, "PEERQ_TOKEN"),
	}
	model, effort := cmp.Or(j.Model, w.cfg.Model), cmp.Or(j.Effort, w.cfg.Effort)
	var modelArgs []string
	if model != "" {
		modelArgs = append(modelArgs, "-c", fmt.Sprintf("model=%q", model))
	}
	if effort != "" {
		modelArgs = append(modelArgs, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
	}
	session, err := w.session(j.Thread)
	if err != nil {
		// Starting fresh would orphan the old session; a broken map needs a person.
		return outcome{class: classTerminal, reason: err.Error()}
	}
	var args []string
	if session != "" {
		args = append(append(append(append([]string{}, w.cfg.Resume...), modelArgs...), mcpArgs...), session, "-")
	} else {
		args = append(append(append(append([]string{}, w.cfg.Args...), modelArgs...), mcpArgs...), "-")
	}

	cmd := exec.CommandContext(ctx, w.cfg.Codex, args...)
	cmd.Dir = w.cfg.Workdir
	cmd.Stdin = strings.NewReader(w.prompt(j, attempt))
	cmd.Env = w.agentEnv()
	// Own process group, so the timeout takes the agent's children too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second

	out, err := createRunLog(filepath.Join(w.cfg.State, "runs"), j.ID, attempt)
	if err != nil {
		return outcome{class: classTransient, reason: err.Error()}
	}
	runLog := out.Name()
	defer out.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return outcome{class: classTransient, reason: err.Error()}
	}
	stderr := &tailBuf{max: 8 << 10}
	cmd.Stderr = io.MultiWriter(out, stderr)
	log.Info("agent start", "model", model, "effort", effort, "resume", session != "", "timeout", timeout, "log", runLog)
	if err := cmd.Start(); err != nil {
		return outcome{class: classTransient, reason: err.Error()}
	}
	events := io.TeeReader(stdout, out)
	agentErr, scanErr := scanEvents(events, func(id string) {
		if session == "" {
			if err := w.rememberSession(j.Thread, id); err != nil { // at once: a crash later must not lose it
				log.Error("save session", "err", err)
			}
		}
	})
	if scanErr != nil {
		// Keep the pipe drained, or the agent blocks writing and Wait never returns.
		log.Warn("agent events", "err", scanErr)
		io.Copy(io.Discard, events)
	}
	err = cmd.Wait()
	return classify(runEnd{
		timedOut: ctx.Err() == context.DeadlineExceeded, exitErr: err, agentErr: agentErr,
		stderr: stderr.String(), scanErr: scanErr, resumed: session != "", timeout: timeout,
	})
}

// tailBuf keeps the last max bytes written to it.
type tailBuf struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// Patterns over the agent's error text. The auth ones include Codex
// 0.163.0's refresh failures (login/src/auth/manager.rs); the terminal ones
// its config errors, printed to stderr before any JSON event
// (exec/src/lib.rs); "Session not found" is its failed resume.
var (
	authRe   = regexp.MustCompile(`(?i)\b401\b|unauthori[sz]ed|refresh[ _]token|could not be refreshed|sign in again|log out and sign in|signed in to another account|not logged in|log ?in again|token (has )?expired|invalid_grant`)
	rateRe   = regexp.MustCompile(`(?i)\b429\b|rate[ _]limit|usage limit|too many requests|quota`)
	resumeRe = regexp.MustCompile(`(?i)session not found|thread not found|no session|cannot resume|failed to resume|rollout`)
	termRe   = regexp.MustCompile(`(?i)\b40[03]\b|invalid_request_error|not supported|unsupported|unknown model|model_not_found|invalid value|unknown variant|forbidden|permission denied|error loading config|error parsing -c|error loading rules`)
	waitRe   = regexp.MustCompile(`(?i)(?:retry[- ]after|try again in)\D{0,3}(\d+)\s*(ms|s|sec|seconds?|m|min|minutes?|h|hours?)?\b`)
	// Codex formats a known reset as local time: "3:04 PM", or
	// "Oct 23rd, 2026 3:04 PM" when it is not today (protocol/src/error.rs).
	resetRe = regexp.MustCompile(`(?i)try again at ((?:([A-Z][a-z]{2}) (\d{1,2})(?:st|nd|rd|th), (\d{4}) )?(\d{1,2}:\d{2} [AP]M))`)
)

// runEnd is how an agent run ended, as the worker saw it.
type runEnd struct {
	timedOut bool
	exitErr  error
	agentErr string // last structured error from the JSON events
	stderr   string // tail of stderr: config and early resume failures land only here
	scanErr  error
	resumed  bool
	timeout  time.Duration
}

// classify turns how the agent ended into a failure class for the server.
// Order matters: a 429 is not a terminal 4xx, an auth failure is not a
// network blip. Exit 0 without a reply is no_reply; the server ignores the
// class when the reply already settled the job.
func classify(r runEnd) outcome {
	if r.timedOut {
		return outcome{class: classTimeout, reason: fmt.Sprintf("agent timed out after %s", r.timeout)}
	}
	msg := r.agentErr
	if msg == "" && r.exitErr != nil {
		msg = lastLines(r.stderr, 5)
	}
	if msg == "" && r.exitErr == nil && r.scanErr == nil {
		return outcome{class: classNoReply, reason: "agent exited without replying"}
	}
	reason := msg
	switch {
	case reason == "" && r.scanErr != nil:
		reason = fmt.Sprintf("reading agent events: %v", r.scanErr)
	case reason == "":
		reason = fmt.Sprintf("agent: %v", r.exitErr)
	}
	o := outcome{reason: reason}
	switch {
	case authRe.MatchString(msg):
		o.class = classAuth
	case rateRe.MatchString(msg):
		o.class, o.retryAfter = classRateLimit, retryAfter(msg, time.Now())
	case r.resumed && resumeRe.MatchString(msg):
		o.class = classResume
	case termRe.MatchString(msg):
		o.class = classTerminal
	default:
		o.class = classTransient
	}
	return o
}

// lastLines returns the last n non-empty lines of s.
func lastLines(s string, n int) string {
	var out []string
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			out = append([]string{l}, out...)
		}
	}
	return strings.Join(out, "\n")
}

// retryAfter reads the wait a rate-limit error names: "retry after 30s",
// "try again in 5 minutes", or Codex's absolute local reset time.
func retryAfter(msg string, now time.Time) time.Duration {
	if m := resetRe.FindStringSubmatch(msg); m != nil {
		loc := now.Location()
		var at time.Time
		var err error
		if m[2] != "" {
			at, err = time.ParseInLocation("Jan 2 2006 3:04 PM", m[2]+" "+m[3]+" "+m[4]+" "+strings.ToUpper(m[5]), loc)
		} else {
			var clock time.Time
			if clock, err = time.ParseInLocation("3:04 PM", strings.ToUpper(m[5]), loc); err == nil {
				y, mo, d := now.Date()
				at = time.Date(y, mo, d, clock.Hour(), clock.Minute(), 0, 0, loc)
				if at.Before(now) { // minutes are rounded down; a reset never lies in the past
					at = at.Add(time.Minute)
				}
			}
		}
		if err == nil && at.After(now) {
			return at.Sub(now)
		}
	}
	m := waitRe.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	unit := time.Second
	switch u := strings.ToLower(m[2]); {
	case u == "ms":
		unit = time.Millisecond
	case strings.HasPrefix(u, "m"):
		unit = time.Minute
	case strings.HasPrefix(u, "h"):
		unit = time.Hour
	}
	return time.Duration(n) * unit
}

// agentEnv is explicit: no bot tokens or Telegram state leak into the agent.
func (w *worker) agentEnv() []string {
	env := []string{"PEERQ_TOKEN=" + w.cli.cfg.Token}
	for _, k := range []string{"HOME", "USER", "LOGNAME", "PATH", "LANG", "LC_ALL", "TZ", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	if h := cmp.Or(w.codexHome, w.cfg.CodexHome); h != "" {
		env = append(env, "CODEX_HOME="+h)
	}
	return append(env, w.cfg.Env...)
}

// scanEvents reads the agent's JSONL events to EOF. It reports the session
// id the moment "thread.started" carries it, and returns the last error the
// agent printed ("error" message, "turn.failed" error.message) and any read
// error.
func scanEvents(r io.Reader, onSession func(string)) (agentErr string, err error) {
	agentErr, _, err = scanAgent(r, onSession)
	return agentErr, err
}

// scanAgent is scanEvents that also returns the text of the last
// agent_message item: the image executor's caption.
func scanAgent(r io.Reader, onSession func(string)) (agentErr, lastMessage string, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	seen := false
	for sc.Scan() {
		var ev struct {
			Type      string `json:"type"`
			ThreadID  string `json:"thread_id"`
			SessionID string `json:"session_id"`
			Message   string `json:"message"`
			Error     *struct {
				Message string `json:"message"`
			} `json:"error"`
			Item *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if id := cmp.Or(ev.ThreadID, ev.SessionID); id != "" && !seen {
			seen = true
			onSession(id)
		}
		switch {
		case ev.Type == "error" && ev.Message != "":
			agentErr = ev.Message
		case ev.Error != nil && ev.Error.Message != "":
			agentErr = ev.Error.Message
		case ev.Type == "item.completed" && ev.Item != nil && ev.Item.Type == "agent_message":
			lastMessage = ev.Item.Text
		}
	}
	return agentErr, lastMessage, sc.Err()
}

func (w *worker) sessionsPath() string {
	return filepath.Join(cmp.Or(w.state, w.cfg.State), "sessions.json")
}

// loadSessions reads the thread -> session map. A missing file is an empty
// map; a broken one is an error, never an empty map that the next save would
// write over the old entries. Caller holds w.smu.
func (w *worker) loadSessions() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(w.sessionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", w.sessionsPath(), err)
	}
	return m, nil
}

func (w *worker) session(thread string) (string, error) {
	w.smu.Lock()
	defer w.smu.Unlock()
	m, err := w.loadSessions()
	return m[thread], err
}

func (w *worker) editSessions(edit func(map[string]string) bool) error {
	w.smu.Lock()
	defer w.smu.Unlock()
	m, err := w.loadSessions()
	if err != nil {
		return err
	}
	if !edit(m) {
		return nil
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return writeAtomic(w.sessionsPath(), b, 0o600)
}

func (w *worker) rememberSession(thread, id string) error {
	return w.editSessions(func(m map[string]string) bool { m[thread] = id; return true })
}

func (w *worker) forgetSession(thread string) error {
	return w.editSessions(func(m map[string]string) bool {
		_, ok := m[thread]
		delete(m, thread)
		return ok
	})
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '#' || r == ' ' {
			return '_'
		}
		return r
	}, s)
}

// createRunLog opens a new log for one agent run. A manual retry restarts the
// attempt count, so the name carries the start time as well, and the file is
// created exclusively: an earlier run's log is never overwritten.
func createRunLog(dir, job string, attempt int) (*os.File, error) {
	base := fmt.Sprintf("%s-%d-%s", safeName(job), attempt, time.Now().UTC().Format("20060102T150405Z"))
	for i := 0; ; i++ {
		name := base + ".jsonl"
		if i > 0 {
			name = fmt.Sprintf("%s.%d.jsonl", base, i)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !errors.Is(err, os.ErrExist) || i == 99 {
			return f, err
		}
	}
}
