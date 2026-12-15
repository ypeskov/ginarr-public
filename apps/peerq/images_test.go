package main

import (
	"bytes"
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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Images (docs/peerq.md, "Images"): kind image, the image executor,
// attachments, uploads, and participants with restrictions.

const tokTgbot = "tgbot-token"

var participants3 = map[string]bool{"ginarr": true, "aldaman": true, "tgbot": true}

func pngBytes(n int) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, n)...)
}

func askImage(t *testing.T, s *Store, from, body string, refs ...string) *Message {
	t.Helper()
	m, err := s.Ask(AskIn{From: from, To: "aldaman", Kind: kindImage, Subject: "draw", Body: body, Attachments: refs}, participants3)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func claimImage(t *testing.T, s *Store) *Job {
	t.Helper()
	j, err := s.Claim(closedChan(), ClaimIn{Worker: "aldaman", Home: "codex-peerq-img", Primary: true, Kinds: []string{kindImage}})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// The regular worker never gets an image job; the image executor gets only
// its kinds; an image thread is never bound to a home.
func TestImageRouting(t *testing.T) {
	s, clock := clockedStore(t, t.TempDir())
	img := askImage(t, s, "ginarr", "a red circle")
	if j := claimAs(t, s, "codex-peerq-1", true); j != nil {
		t.Fatalf("regular worker got %+v", j)
	}
	if j, _ := s.Claim(closedChan(), ClaimIn{Worker: "aldaman", Kinds: []string{"question"}}); j != nil {
		t.Fatalf("a question executor got %+v", j)
	}
	*clock = clock.Add(time.Second)
	q := ask(t, s, "")
	j := claimImage(t, s)
	if j == nil || j.Thread != img.Thread || j.Kind != kindImage {
		t.Fatalf("image claim: %+v", j)
	}
	if j := claimImage(t, s); j != nil {
		t.Fatalf("image executor got a review job: %+v", j)
	}
	if j := claimAs(t, s, "codex-peerq-1", true); j == nil || j.Thread != q.Thread {
		t.Fatalf("regular worker: %+v", j)
	}
	if _, ok := s.bound[img.Thread]; ok {
		t.Fatal("an image thread was bound to a home")
	}
	if s.bound[q.Thread] != "codex-peerq-1" {
		t.Fatalf("review thread bound to %q", s.bound[q.Thread])
	}
}

// Two executors of one worker: each hello ends only its own runs and lifts
// only its own holds, also after a restart of the store.
func TestImageExecutorHelloScoped(t *testing.T) {
	dir := t.TempDir()
	s, clock := clockedStore(t, dir)
	ask(t, s, "")
	*clock = clock.Add(time.Second)
	askImage(t, s, "ginarr", "a cat")
	reg := claimAs(t, s, "codex-peerq-1", true)
	img := claimImage(t, s)
	if reg == nil || img == nil {
		t.Fatalf("claims: %+v %+v", reg, img)
	}
	imgInfo := WorkerInfo{Homes: []string{"codex-peerq-img"}, Kinds: []string{kindImage}, Effort: "low"}
	if err := s.Hello("aldaman", imgInfo); err != nil {
		t.Fatal(err)
	}
	if got := s.Job(img.ID); got.Run != "" || got.State != jobPending {
		t.Fatalf("image run after the image hello: %+v", got)
	}
	if got := s.Job(reg.ID); got.Run != reg.Run || got.State != jobRunning {
		t.Fatalf("the image hello ended a regular run: %+v", got)
	}
	// Both fail on auth: one hold per home.
	*clock = clock.Add(time.Hour)
	img = claimImage(t, s)
	finishRun(t, s, reg, classAuth, 0)
	finishRun(t, s, img, classAuth, 0)
	st := s.Status()
	if st.Workers["aldaman:image"] == nil || st.Workers["aldaman:image"].Holds["codex-peerq-img"] == "" {
		t.Fatalf("image executor entry: %+v", st.Workers)
	}
	if h := st.Workers["aldaman"].Holds; h["codex-peerq-1"] == "" || h["codex-peerq-img"] != "" {
		t.Fatalf("regular entry holds: %+v", h)
	}
	if err := s.Hello("aldaman", WorkerInfo{Homes: []string{"codex-peerq-1"}}); err != nil {
		t.Fatal(err)
	}
	if s.hold["aldaman/codex-peerq-1"] != "" || s.hold["aldaman/codex-peerq-img"] == "" {
		t.Fatalf("regular hello lifted: %v", s.hold)
	}
	s.Close()
	r := testStore(t, dir)
	if r.hold["aldaman/codex-peerq-1"] != "" || r.hold["aldaman/codex-peerq-img"] == "" || !r.kindHomes["codex-peerq-img"] {
		t.Fatalf("replayed holds: %v %v", r.hold, r.kindHomes)
	}
	if err := r.Hello("aldaman", imgInfo); err != nil {
		t.Fatal(err)
	}
	if len(r.hold) != 0 {
		t.Fatalf("image hello left %v", r.hold)
	}
}

func TestParticipantPolicy(t *testing.T) {
	s := testStore(t, t.TempDir())
	s.SetPolicy("tgbot", Policy{Kinds: []string{kindImage}, AskTo: []string{"aldaman"}, MaxNewThreadsPerDay: 2})
	try := func(from, to, kind string) error {
		_, err := s.Ask(AskIn{From: from, To: to, Kind: kind, Subject: "s", Body: "b"}, participants3)
		return err
	}
	if err := try("tgbot", "aldaman", "question"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("question: %v", err)
	}
	if err := try("tgbot", "aldaman", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("default kind: %v", err)
	}
	if err := try("tgbot", "ginarr", kindImage); !errors.Is(err, ErrForbidden) {
		t.Fatalf("image to ginarr: %v", err)
	}
	m := askImage(t, s, "tgbot", "a dog")
	askImage(t, s, "tgbot", "a fox")
	if err := try("tgbot", "aldaman", kindImage); !errors.Is(err, ErrLimit) {
		t.Fatalf("over its own daily limit: %v", err)
	}
	if err := try("ginarr", "aldaman", kindImage); err != nil {
		t.Fatalf("ginarr is not restricted: %v", err)
	}
	// An image thread takes one request and its answer, from nobody else.
	for _, who := range []string{"tgbot", "aldaman"} {
		if _, err := s.Reply(ReplyIn{From: who, Thread: m.Thread, Body: "more"}); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s replied in an image thread: %v", who, err)
		}
	}
	// A restricted participant replies only in threads of its kinds.
	q, err := s.Ask(AskIn{From: "ginarr", To: "tgbot", Kind: "question", Subject: "q", Body: "hi"}, participants3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(ReplyIn{From: "tgbot", Thread: q.Thread, Body: "hello"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("tgbot replied in a question thread: %v", err)
	}
	st := s.StatusOf("tgbot")
	if st.Jobs[jobPending] != 2 || st.Threads["open"] != 3 {
		t.Fatalf("tgbot's status: %+v", st)
	}
}

func TestAnswerWithAttachment(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	m := askImage(t, s, "tgbot", "a red circle")
	j := claimImage(t, s)
	img := pngBytes(100)
	file := FileIn{Name: "../../evil name.png", Mime: "image/png", Data: img}
	ans := func(run, body string, files ...FileIn) (*Message, error) {
		return s.Answer(AnswerIn{Worker: "aldaman", Job: j.ID, Run: run, Body: body, Files: files})
	}
	if _, err := ans("r-other", "x", file); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong run: %v", err)
	}
	if _, err := s.Answer(AnswerIn{Worker: "ginarr", Job: j.ID, Run: j.Run, Body: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not the job's worker: %v", err)
	}
	if _, err := ans(j.Run, "x", FileIn{Mime: "image/png", Data: []byte("GIF89a....")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad magic: %v", err)
	}
	if _, err := ans(j.Run, "x", FileIn{Mime: "image/jpeg", Data: img}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mime mismatch: %v", err)
	}
	if _, err := ans(j.Run, "x", FileIn{Mime: "image/gif", Data: img}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("gif: %v", err)
	}
	if _, err := ans(j.Run, "x", file, file); !errors.Is(err, ErrLimit) {
		t.Fatalf("two files: %v", err)
	}
	s.limits.MaxAttachmentBytes = 50
	if _, err := ans(j.Run, "x", file); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized: %v", err)
	}
	s.limits.MaxAttachmentBytes = 10 << 20
	if _, err := os.Stat(filepath.Join(dir, "blobs")); err == nil {
		t.Fatal("a refused answer wrote a blob")
	}
	got, err := ans(j.Run, "A red circle.", file)
	if err != nil {
		t.Fatal(err)
	}
	a := got.Attachments[0]
	if got.InReplyTo != m.Seq || got.To != "tgbot" || len(got.Attachments) != 1 || a.Name != "evil_name.png" ||
		a.Size != int64(len(img)) || a.Mime != "image/png" {
		t.Fatalf("answer: %+v", got)
	}
	if b, _ := os.ReadFile(s.blobPath(a.SHA256)); !bytes.Equal(b, img) {
		t.Fatal("blob content")
	}
	if j2 := s.Job(j.ID); j2.State != jobSucceeded || j2.Run != j.Run {
		t.Fatalf("job after answer: %+v", j2)
	}
	// Repeated after a lost response: the same message; changed: a conflict.
	if again, err := ans(j.Run, "A red circle.", file); err != nil || again.Seq != got.Seq {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if _, err := ans(j.Run, "Another.", file); !errors.Is(err, ErrConflict) {
		t.Fatalf("second answer: %v", err)
	}
	if _, _, err := s.BlobFor("tgbot", m.Thread, a.SHA256); err != nil {
		t.Fatalf("requester reads the blob: %v", err)
	}
	if _, _, err := s.BlobFor("ginarr", m.Thread, a.SHA256); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-participant: %v", err)
	}
	if _, _, err := s.BlobFor("ginarr", "", a.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-participant without thread: %v", err)
	}
	other := ask(t, s, "")
	if _, _, err := s.BlobFor("aldaman", other.Thread, a.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sha of another thread: %v", err)
	}
	inbox := s.Inbox("tgbot")
	if len(inbox) != 1 || len(inbox[0].Attachments) != 1 {
		t.Fatalf("inbox: %+v", inbox)
	}
	if f := s.Feed("tgbot", 0, 0); len(f.Items) != 2 || len(f.Items[1].Attachments) != 1 {
		t.Fatalf("feed: %+v", f.Items)
	}
	md, _ := filepath.Glob(filepath.Join(dir, "threads", "*", "*", m.Thread, "002-aldaman.md"))
	if len(md) != 1 || !fileHas(t, md[0], "sha256: "+a.SHA256) || !fileHas(t, md[0], "mime: image/png") {
		t.Fatalf("rendered message: %v", md)
	}
	// Replay rebuilds the message; a missing blob is reported, not fatal.
	s.Close()
	os.Remove(s.blobPath(a.SHA256))
	r := testStore(t, dir)
	v, _ := r.Read(m.Thread, "tgbot", 0, 0)
	if len(v.Messages) != 2 || len(v.Messages[1].Attachments) != 1 || v.Messages[1].Attachments[0] != a {
		t.Fatalf("replayed: %+v", v.Messages)
	}
	if r.Job(j.ID).State != jobSucceeded {
		t.Fatal("replayed job")
	}
}

func TestUploadsAndReferences(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	img := pngBytes(10)
	if _, err := s.Upload("tgbot", "image/png", []byte("not an image")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad magic: %v", err)
	}
	up, err := s.Upload("tgbot", "image/png", img)
	if err != nil {
		t.Fatal(err)
	}
	n := s.n
	if again, err := s.Upload("tgbot", "image/png", img); err != nil || again.SHA256 != up.SHA256 || s.n != n {
		t.Fatalf("repeated upload: %+v %v, events %d -> %d", again, err, n, s.n)
	}
	if _, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Kind: kindImage, Subject: "s", Body: "b",
		Attachments: []string{up.SHA256}}, participants3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("someone else's upload: %v", err)
	}
	m := askImage(t, s, "tgbot", "redraw it in blue", up.SHA256)
	if len(m.Attachments) != 1 || m.Attachments[0].Name != "ref-1.png" || m.Attachments[0].SHA256 != up.SHA256 {
		t.Fatalf("request attachments: %+v", m.Attachments)
	}
	five := []string{}
	for i := range 5 {
		u, err := s.Upload("tgbot", "image/png", pngBytes(20+i))
		if err != nil {
			t.Fatal(err)
		}
		five = append(five, u.SHA256)
	}
	if _, err := s.Ask(AskIn{From: "tgbot", To: "aldaman", Kind: kindImage, Subject: "s", Body: "b",
		Attachments: five}, participants3); !errors.Is(err, ErrLimit) {
		t.Fatalf("five refs: %v", err)
	}
	if _, _, err := s.BlobFor("tgbot", "", up.SHA256); err != nil {
		t.Fatalf("uploader: %v", err)
	}
	if _, _, err := s.BlobFor("aldaman", m.Thread, up.SHA256); err != nil {
		t.Fatalf("the drawer: %v", err)
	}
	if _, _, err := s.BlobFor("ginarr", "", up.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger: %v", err)
	}
	// In a reply, a file already attached in the thread may be referenced.
	gu, _ := s.Upload("ginarr", "image/png", pngBytes(30))
	q, err := s.Ask(AskIn{From: "ginarr", To: "aldaman", Subject: "look", Body: "see", Attachments: []string{gu.SHA256}}, participants3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(ReplyIn{From: "aldaman", Thread: q.Thread, Body: "this one", Attachments: []string{gu.SHA256}}); err != nil {
		t.Fatalf("reply with the thread's file: %v", err)
	}
	if _, err := s.Reply(ReplyIn{From: "ginarr", Thread: q.Thread, Body: "and", Attachments: []string{up.SHA256}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reply with a foreign upload: %v", err)
	}
	// Replay rebuilds who uploaded what.
	s.Close()
	r := testStore(t, dir)
	if _, err := r.Ask(AskIn{From: "tgbot", To: "aldaman", Kind: kindImage, Subject: "s2", Body: "again",
		Attachments: []string{up.SHA256}}, participants3); err != nil {
		t.Fatalf("after replay, own upload: %v", err)
	}
	if _, err := r.Ask(AskIn{From: "ginarr", To: "aldaman", Kind: kindImage, Subject: "s3", Body: "b",
		Attachments: []string{up.SHA256}}, participants3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("after replay, foreign upload: %v", err)
	}
}

func imageServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	cfg := &ServeConfig{Participants: map[string]*Participant{
		"ginarr": {TokenSHA256: sha(tokGinarr)},
		"aldaman": {TokenSHA256: sha(tokAldaman), Worker: true,
			ScopedTokens: []ScopedToken{{TokenSHA256: sha(tokImager), Scope: scopeImageWorker, Homes: []string{"codex-peerq-img"}}}},
		"tgbot": {TokenSHA256: sha(tokTgbot), Kinds: []string{kindImage}, AskTo: []string{"aldaman"}},
	}}
	s := testStore(t, t.TempDir())
	ts := httptest.NewServer(newServer(cfg, s, slog.New(slog.NewTextHandler(io.Discard, nil))).handler())
	t.Cleanup(ts.Close)
	return ts, s
}

func TestImagesHTTP(t *testing.T) {
	ts, s := imageServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	kro := &ClientConfig{URL: ts.URL, Token: tokTgbot}
	kapi := newAPIClient(kro)
	ref := filepath.Join(t.TempDir(), "draft.png")
	os.WriteFile(ref, pngBytes(40), 0o600)
	sha, err := kapi.upload(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	req := func(token, method, path, ctype string, body []byte) int {
		r, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		if ctype != "" {
			r.Header.Set("Content-Type", ctype)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := req(tokTgbot, "POST", "/api/upload", "image/jpeg", pngBytes(5)); c != 400 {
		t.Fatalf("upload with the wrong type: %d", c)
	}
	s.limits.MaxAttachmentBytes = 20
	if c := req(tokTgbot, "POST", "/api/upload", "image/png", pngBytes(40)); c != 429 {
		t.Fatalf("oversized upload: %d", c)
	}
	s.limits.MaxAttachmentBytes = 10 << 20
	ask(t, s, "") // ginarr's own job: not tgbot's business
	out, err := callTool(ctx, kro, "ask", map[string]any{"to": "aldaman", "kind": "image", "subject": "draw",
		"body": "a cat over the draft", "attachments": []string{sha}})
	if err != nil {
		t.Fatal(err)
	}
	var m Message
	json.Unmarshal(out, &m)
	if len(m.Attachments) != 1 {
		t.Fatalf("ask: %s", out)
	}
	if _, err := callTool(ctx, kro, "ask", map[string]any{"to": "aldaman", "kind": "question", "subject": "q", "body": "b"}); err == nil {
		t.Fatal("tgbot opened a question thread")
	}
	var st Status
	if _, err := kapi.get(ctx, "/api/status", &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Waiting) != 1 || st.Waiting[0].Thread != m.Thread || st.Workers["aldaman"] == nil {
		t.Fatalf("tgbot's status: %+v", st)
	}
	for _, p := range []string{"/api/retry?job=x", "/api/claim?timeout=1s", "/api/hello", "/api/answer"} {
		if c := req(tokTgbot, "POST", p, "", nil); c != 403 {
			t.Fatalf("tgbot %s: %d", p, c)
		}
	}
	if c := req(tokGinarr, "GET", "/api/blob?thread="+urlq(m.Thread)+"&sha256="+sha, "", nil); c != 403 {
		t.Fatalf("ginarr reads tgbot's thread blob: %d", c)
	}
	j := claimImage(t, s)
	img := pngBytes(77)
	aapi := newAPIClient(&ClientConfig{URL: ts.URL, Token: tokAldaman})
	var ans Message
	if _, err := aapi.post(ctx, "/api/answer", answerReq{Job: j.ID, Run: j.Run, Body: "A cat.",
		Attachments: []FileIn{{Name: "image.png", Mime: "image/png", Data: img}}}, &ans); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "out")
	paths, err := fetchFiles(ctx, kapi, m.Thread, 0, dir)
	if err != nil || len(paths) != 2 {
		t.Fatalf("fetch: %v %v", paths, err)
	}
	if b, _ := os.ReadFile(paths[1]); !bytes.Equal(b, img) || filepath.Base(paths[1]) != m.Thread+"-2-1.png" {
		t.Fatalf("fetched %s", paths[1])
	}
	if paths, err := fetchFiles(ctx, kapi, m.Thread, 1, dir); err != nil || len(paths) != 1 || !strings.HasSuffix(paths[0], "-1-1.png") {
		t.Fatalf("fetch -seq 1: %v %v", paths, err)
	}
}

// imageRig: a server, and an image executor slot whose fake Codex runs
// script with $CODEX_HOME set.
func imageRig(t *testing.T, script string) (*httptest.Server, *Store, *worker, string) {
	t.Helper()
	ts, s := imageServer(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "codex-peerq-img")
	state := filepath.Join(dir, "state")
	os.MkdirAll(filepath.Join(state, "runs"), 0o700)
	os.MkdirAll(home, 0o700)
	os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0o600)
	agent := filepath.Join(dir, "fake-codex")
	os.WriteFile(agent, []byte("#!/bin/sh\ncat > \"$CODEX_HOME/../prompt.txt\"\nenv > \"$CODEX_HOME/../env.txt\"\n"+script), 0o700)
	cfg := &WorkerConfig{Codex: agent, Workdir: dir, State: state, Timeout: "10s", CodexHome: home, Homes: []string{home},
		Kinds: []string{kindImage}, ImageArgs: []string{"exec"}, ImageEffort: "low", MaxImageBytes: 10 << 20}
	// The executor runs on its scoped token, as installed.
	w := &worker{cfg: cfg, cli: newAPIClient(&ClientConfig{URL: ts.URL, Token: tokImager}), timeout: 10 * time.Second,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), home: "codex-peerq-img", codexHome: home, state: state, primary: true}
	return ts, s, w, home
}

// writePNG is the fake Codex's image tool: a PNG in the session's directory.
const writePNG = `mkdir -p "$CODEX_HOME/generated_images/sess-1"
printf '\211PNG\r\n\032\nnew-picture' > "$CODEX_HOME/generated_images/sess-1/exec-a.png"
`

func runImageJob(t *testing.T, s *Store, w *worker) (*Job, outcome) {
	t.Helper()
	j := claimImage(t, s)
	if j == nil {
		t.Fatal("no image job")
	}
	return j, w.runImage(context.Background(), j, 1, w.log)
}

func lastMessage(t *testing.T, s *Store, thread string) *Message {
	t.Helper()
	v, _ := s.Read(thread, "aldaman", 0, 0)
	return v.Messages[len(v.Messages)-1]
}

func TestImageExecutorAttaches(t *testing.T) {
	_, s, w, home := imageRig(t, `echo '{"type":"thread.started","thread_id":"sess-1"}'
`+writePNG+`
for p in $(grep '^  /' "$CODEX_HOME/../prompt.txt"); do [ -f "$p" ] && echo "$p" >> "$CODEX_HOME/../seen.txt"; done
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"A red\ncircle."}}'
`)
	up, _ := s.Upload("tgbot", "image/png", pngBytes(9))
	m := askImage(t, s, "tgbot", "redraw ref-1 in red", up.SHA256)
	j, out := runImageJob(t, s, w)
	if out.class != "" {
		t.Fatalf("outcome: %+v", out)
	}
	ans := lastMessage(t, s, m.Thread)
	if ans.Body != "A red circle." || len(ans.Attachments) != 1 || ans.Attachments[0].Size != 19 {
		t.Fatalf("answer: %+v", ans)
	}
	prompt, _ := os.ReadFile(filepath.Join(home, "..", "prompt.txt"))
	ref := filepath.Join(w.cfg.State, "jobs", safeName(j.ID)+"-"+j.Run, "in", "ref-1.png")
	if !strings.Contains(string(prompt), "  "+ref+"\n") || !strings.Contains(string(prompt), "redraw ref-1 in red") ||
		!strings.Contains(string(prompt), "referenced_image_paths may contain only the paths listed above") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if strings.Count(string(prompt), "\n  /") != 1 {
		t.Fatalf("the prompt names other paths:\n%s", prompt)
	}
	if seen, _ := os.ReadFile(filepath.Join(home, "..", "seen.txt")); string(seen) != ref+"\n" {
		t.Fatalf("the agent saw refs %q, want %q", seen, ref)
	}
	if _, err := os.Stat(filepath.Join(w.cfg.State, "jobs", safeName(j.ID)+"-"+j.Run)); !os.IsNotExist(err) {
		t.Fatalf("job dir left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "generated_images", "sess-1")); !os.IsNotExist(err) {
		t.Fatalf("generated image left in the home: %v", err)
	}
	env, _ := os.ReadFile(filepath.Join(home, "..", "env.txt"))
	if strings.Contains(string(env), "PEERQ_TOKEN") || !strings.Contains(string(env), "CODEX_HOME="+home) {
		t.Fatalf("agent env:\n%s", env)
	}
}

func TestImageExecutorOutcomes(t *testing.T) {
	started := `echo '{"type":"thread.started","thread_id":"sess-1"}'
`
	caption := `echo '{"type":"item.completed","item":{"type":"agent_message","text":"I cannot draw that."}}'
`
	cases := []struct {
		name, script string
		maxBytes     int64
		class        string // outcome; "" = answered
		body         string // part of the answer
		files        int
	}{
		{"refusal", started + caption, 0, "", "I cannot draw that.", 0},
		{"silent", started, 0, classNoReply, "", 0},
		{"oversized", started + writePNG, 10, "", "more than the 10 allowed", 0},
		{"not an image", started + `mkdir -p "$CODEX_HOME/generated_images/sess-1"; echo hello > "$CODEX_HOME/generated_images/sess-1/x.png"`, 0, "", "not a PNG", 0},
		{"symlink", started + `mkdir -p "$CODEX_HOME/generated_images/sess-1"; ln -s "$CODEX_HOME/auth.json" "$CODEX_HOME/generated_images/sess-1/x.png"`, 0, "", "symlink", 0},
		{"two images", started + writePNG + `sleep 0.05; printf '\211PNG\r\n\032\nnewest' > "$CODEX_HOME/generated_images/sess-1/exec-b.png"`, 0, "", "Image attached.", 1},
		{"rate limit", started + `echo '{"type":"error","message":"429 usage limit, try again in 5 minutes"}'; exit 1`, 0, classRateLimit, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, s, w, _ := imageRig(t, c.script)
			if c.maxBytes > 0 {
				w.cfg.MaxImageBytes = c.maxBytes
			}
			m := askImage(t, s, "tgbot", "a cat")
			_, out := runImageJob(t, s, w)
			if out.class != c.class {
				t.Fatalf("outcome %+v, want class %q", out, c.class)
			}
			last := lastMessage(t, s, m.Thread)
			if c.body == "" {
				if last.Seq != 1 {
					t.Fatalf("answered: %+v", last)
				}
				return
			}
			if last.Seq != 2 || !strings.Contains(last.Body, c.body) || len(last.Attachments) != c.files {
				t.Fatalf("answer: %+v", last)
			}
			if c.name == "two images" {
				_, path, _ := s.BlobFor("tgbot", m.Thread, last.Attachments[0].SHA256)
				if b, _ := os.ReadFile(path); !bytes.HasSuffix(b, []byte("newest")) {
					t.Fatalf("not the newest: %q", b)
				}
			}
		})
	}
}

// Only what the run added counts: names from before, and old files, do not.
func TestHarvestInventory(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "generated_images", "s1")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "old.png"), pngBytes(1), 0o600)
	before := imageInventory(home)
	if !before["s1/old.png"] {
		t.Fatalf("inventory: %v", before)
	}
	start := time.Now()
	if img, n, err := harvestImage(home, "s1", before, start, 1<<20); img != nil || n != 0 || err != nil {
		t.Fatalf("an earlier file counted: %v %d %v", img, n, err)
	}
	stale := filepath.Join(dir, "stale.png")
	os.WriteFile(stale, pngBytes(2), 0o600)
	os.Chtimes(stale, start.Add(-time.Hour), start.Add(-time.Hour))
	if img, _, _ := harvestImage(home, "s1", before, start, 1<<20); img != nil {
		t.Fatal("a file older than the run counted")
	}
	if _, _, err := harvestImage(home, "../etc", before, start, 1<<20); err == nil {
		t.Fatal("a session id with a slash was used")
	}
	if img, _, err := harvestImage(home, "none", before, start, 1<<20); img != nil || err != nil {
		t.Fatalf("missing session dir: %v %v", img, err)
	}
	// A symlinked session directory is refused, not followed.
	os.Symlink(dir, filepath.Join(home, "generated_images", "s2"))
	os.WriteFile(filepath.Join(dir, "new.png"), pngBytes(3), 0o600)
	if _, _, err := harvestImage(home, "s2", before, start, 1<<20); err == nil {
		t.Fatal("followed a symlinked session dir")
	}
	if img, n, err := harvestImage(home, "s1", before, start, 1<<20); img == nil || n != 1 || err != nil {
		t.Fatalf("new file: %v %d %v", img, n, err)
	}
}

// peerq draw end to end: upload a draft, ask, the executor answers, the
// file lands in -out; a text answer exits 4.
func TestDrawEndToEnd(t *testing.T) {
	ts, _, w, _ := imageRig(t, `echo '{"type":"thread.started","thread_id":"sess-1"}'
if grep -q 'a refusal' "$CODEX_HOME/../prompt.txt"; then
  echo '{"type":"item.completed","item":{"type":"agent_message","text":"That is not a picture."}}'
  exit 0
fi
`+writePNG)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	go runWorker(wctx, w.cfg, &ClientConfig{URL: ts.URL, Token: tokImager}, w.log)
	kro := &ClientConfig{URL: ts.URL, Token: tokTgbot}
	ref := filepath.Join(t.TempDir(), "draft.png")
	os.WriteFile(ref, pngBytes(12), 0o600)
	out := filepath.Join(t.TempDir(), "pics")
	code, err := drawCmd(ctx, kro, drawIn{To: "aldaman", Prompt: "a red circle over the draft", Out: out, Refs: []string{ref}, Timeout: 20 * time.Second})
	if code != 0 || err != nil {
		t.Fatalf("draw: %d %v", code, err)
	}
	files, _ := filepath.Glob(filepath.Join(out, "*-2-1.png"))
	if len(files) != 1 {
		t.Fatalf("saved: %v", files)
	}
	if b, _ := os.ReadFile(files[0]); !bytes.HasSuffix(b, []byte("new-picture")) {
		t.Fatalf("content %q", b)
	}
	code, err = drawCmd(ctx, kro, drawIn{To: "aldaman", Prompt: "a refusal please", Out: out, Timeout: 20 * time.Second})
	if code != 4 || err != nil {
		t.Fatalf("text answer: %d %v", code, err)
	}
}

func TestImageStalled(t *testing.T) {
	now := time.Now()
	base := func() *Status {
		return &Status{Workers: map[string]*WorkerView{
			"aldaman":       {WorkerInfo: WorkerInfo{Homes: []string{"h1"}}},
			"aldaman:image": {WorkerInfo: WorkerInfo{Homes: []string{"img"}, Kinds: []string{kindImage}}},
		}, Waiting: []*Job{{ID: "t1#1", Thread: "t1", Seq: 1, Worker: "aldaman", Kind: kindImage}}}
	}
	st := base()
	st.Workers["aldaman"].Holds = map[string]string{"h1": "auth"}
	if code, _ := stalled(st, "t1", 1, now); code != 0 {
		t.Fatal("the regular worker's hold stalled an image job")
	}
	st.Workers["aldaman:image"].Holds = map[string]string{"img": "auth"}
	if code, _ := stalled(st, "t1", 1, now); code != 3 {
		t.Fatal("the image home is held")
	}
	st = base()
	delete(st.Workers, "aldaman:image")
	st.Workers["aldaman"].Holds = map[string]string{"h1": "auth"}
	if code, _ := stalled(st, "t1", 1, now); code != 0 {
		t.Fatal("no executor listed: the regular holds say nothing")
	}
	st.Workers["aldaman"].CooldownUntil = now.Add(time.Hour)
	if code, _ := stalled(st, "t1", 1, now); code != 3 {
		t.Fatal("the cooldown is shared")
	}
}

func TestImageConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), 0o600)
		return p
	}
	tok := strings.Repeat("a", 64)
	good := `{"participants": {"ginarr": {"token_sha256": "` + tok + `"}, "aldaman": {"token_sha256": "` + tok + `", "worker": true},
		"tgbot": {"token_sha256": "` + tok + `", "kinds": ["image"], "ask_to": ["aldaman"]}}}`
	c, err := loadServeConfig(write("ok.json", good))
	if err != nil || !c.Participants["tgbot"].policy().restricted() {
		t.Fatalf("serve config: %v", err)
	}
	if _, err := loadServeConfig(write("kind.json", strings.Replace(good, `["image"]`, `["drawing"]`, 1))); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := loadServeConfig(write("to.json", strings.Replace(good, `["aldaman"]`, `["nobody"]`, 1))); err == nil {
		t.Fatal("unknown ask_to accepted")
	}
	scoped := strings.Replace(good, `"worker": true}`, `"worker": true, "scoped_tokens": [{"token_sha256": "`+tok+`", "scope": "image_worker", "homes": ["codex-peerq-img"]}]}`, 1)
	if _, err := loadServeConfig(write("scoped.json", scoped)); err != nil {
		t.Fatalf("scoped token: %v", err)
	}
	if _, err := loadServeConfig(write("scope.json", strings.Replace(scoped, "image_worker", "admin", 1))); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if _, err := loadServeConfig(write("nohomes.json", strings.Replace(scoped, `, "homes": ["codex-peerq-img"]`, "", 1))); err == nil {
		t.Fatal("an image_worker token without homes accepted")
	}
	onGinarr := strings.Replace(good, `"ginarr": {"token_sha256": "`+tok+`"}`,
		`"ginarr": {"token_sha256": "`+tok+`", "scoped_tokens": [{"token_sha256": "`+tok+`", "scope": "image_worker", "homes": ["x"]}]}`, 1)
	if _, err := loadServeConfig(write("scope2.json", onGinarr)); err == nil {
		t.Fatal("image_worker scope on a non-worker accepted")
	}
	wc, err := loadWorkerConfig(write("w.json", `{"kinds": ["image"], "codex_home": "/h/.codex-peerq-img", "image_args": ["exec", "x"]}`))
	if err != nil || !slices.Equal(wc.Homes, []string{"/h/.codex-peerq-img"}) || wc.ImageEffort != "low" {
		t.Fatalf("worker config: %+v %v", wc, err)
	}
	if imagePolicy[1] != "--json" {
		t.Fatal("loading image_args changed the defaults")
	}
	if _, err := loadWorkerConfig(write("w2.json", `{"kinds": ["image"]}`)); err == nil {
		t.Fatal("kinds without a home accepted")
	}
	// The shipped image home config passes the executor's own check.
	home := t.TempDir()
	tmpl, err := os.ReadFile("codex-home/imager.config.toml")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "config.toml"), tmpl, 0o600)
	if err := checkImageHome(home, t.TempDir()); err != nil {
		t.Fatalf("imager.config.toml: %v", err)
	}
	os.WriteFile(filepath.Join(home, "config.toml"), append(tmpl, "\n[mcp_servers.peerq]\nurl = \"x\"\n"...), 0o600)
	if err := checkImageHome(home, t.TempDir()); err == nil {
		t.Fatal("mcp_servers accepted")
	}
	os.WriteFile(filepath.Join(home, "config.toml"), tmpl, 0o600)
	os.Symlink("/nowhere", filepath.Join(home, "AGENTS.md"))
	if err := checkImageHome(home, t.TempDir()); err == nil {
		t.Fatal("AGENTS.md accepted")
	}
}

const tokImager = "imager-token"

// The image executor's scoped token: image jobs only, its own threads and
// references only, nothing else; the body cannot widen it.
func TestImageWorkerScopedToken(t *testing.T) {
	cfg := &ServeConfig{Participants: map[string]*Participant{
		"ginarr": {TokenSHA256: sha(tokGinarr)},
		"aldaman": {TokenSHA256: sha(tokAldaman), Worker: true,
			ScopedTokens: []ScopedToken{{TokenSHA256: sha(tokImager), Scope: scopeImageWorker, Homes: []string{"codex-peerq-img"}}}},
		"tgbot": {TokenSHA256: sha(tokTgbot), Kinds: []string{kindImage}, AskTo: []string{"aldaman"}},
	}}
	if n, sc, h, ok := cfg.identify(tokImager); n != "aldaman" || sc != scopeImageWorker || !slices.Equal(h, []string{"codex-peerq-img"}) || !ok {
		t.Fatalf("identify: %q %q %v %v", n, sc, h, ok)
	}
	if n, sc, h, ok := cfg.identify(tokAldaman); n != "aldaman" || sc != "" || h != nil || !ok {
		t.Fatalf("identify full: %q %q %v %v", n, sc, h, ok)
	}
	s := testStore(t, t.TempDir())
	ts := httptest.NewServer(newServer(cfg, s, slog.New(slog.NewTextHandler(io.Discard, nil))).handler())
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	img := &apiClient{cfg: &ClientConfig{URL: ts.URL, Token: tokImager}, http: http.DefaultClient}
	code := func(method, path string, body any) int {
		_, err := img.do(ctx, method, path, body, nil)
		var he *httpError
		if errors.As(err, &he) {
			return he.code
		}
		if err != nil {
			t.Fatal(err)
		}
		return 200
	}

	// A regular review job, bound to the regular home, and an image job with a reference.
	q := ask(t, s, "")
	if j := claimAs(t, s, "codex-peerq-1", true); j == nil {
		t.Fatal("regular claim")
	} else {
		finishRun(t, s, j, classTransient, 0)
	}
	up, _ := s.Upload("tgbot", "image/png", pngBytes(5))
	other, _ := s.Upload("tgbot", "image/png", pngBytes(6))
	m := askImage(t, s, "tgbot", "redraw", up.SHA256)

	for _, p := range []string{"/api/status", "/api/feed?after=0", "/api/wait?thread=" + urlq(m.Thread)} {
		if c := code("GET", p, nil); c != 403 {
			t.Fatalf("scoped GET %s: %d", p, c)
		}
	}
	if c := code("POST", "/api/retry?job=x", nil); c != 403 {
		t.Fatalf("scoped retry: %d", c)
	}
	if _, err := callTool(ctx, &ClientConfig{URL: ts.URL, Token: tokImager}, "inbox", map[string]any{}); err == nil {
		t.Fatal("scoped token spoke MCP")
	}
	if c := code("POST", "/api/claim?timeout=1s", WorkerInfo{}); c != 403 {
		t.Fatalf("claim without a home: %d", c)
	}
	if c := code("POST", "/api/claim?timeout=1s&home=codex-peerq-1", WorkerInfo{}); c != 403 {
		t.Fatalf("claim as the regular home: %d", c)
	}
	if c := code("POST", "/api/hello", WorkerInfo{Homes: []string{"codex-peerq-1"}}); c != 403 {
		t.Fatalf("hello as the regular home: %d", c)
	}
	if c := code("GET", "/api/read?thread="+urlq(m.Thread), nil); c != 403 {
		t.Fatalf("read before the claim: %d", c)
	}
	// A body without kinds still claims only image jobs: the token decides.
	var j Job
	if ok, err := img.post(ctx, "/api/claim?timeout=2s&home=codex-peerq-img&primary=1", WorkerInfo{}, &j); err != nil || !ok || j.Thread != m.Thread {
		t.Fatalf("scoped claim: %+v %v %v", j, ok, err)
	}
	if c := code("GET", "/api/read?thread="+urlq(m.Thread), nil); c != 200 {
		t.Fatalf("read own image thread: %d", c)
	}
	if c := code("GET", "/api/read?thread="+urlq(q.Thread), nil); c != 403 {
		t.Fatalf("read a regular thread: %d", c)
	}
	if c := code("GET", "/api/blob?thread="+urlq(m.Thread)+"&sha256="+up.SHA256, nil); c != 200 {
		t.Fatalf("blob of its request: %d", c)
	}
	if c := code("GET", "/api/blob?sha256="+up.SHA256, nil); c != 403 {
		t.Fatalf("blob without a thread: %d", c)
	}
	if c := code("GET", "/api/blob?thread="+urlq(m.Thread)+"&sha256="+other.SHA256, nil); c != 403 {
		t.Fatalf("blob not in its request: %d", c)
	}
	if c := code("POST", "/api/finish", finishReq{Job: jobID(q.Thread, 1), Run: "x"}); c != 403 {
		t.Fatalf("finish a regular job: %d", c)
	}
	if c := code("POST", "/api/answer", answerReq{Job: jobID(q.Thread, 1), Run: "x", Body: "x"}); c != 403 {
		t.Fatalf("answer a regular job: %d", c)
	}
	var ans Message
	if _, err := img.post(ctx, "/api/answer", answerReq{Job: j.ID, Run: j.Run, Body: "Done.",
		Attachments: []FileIn{{Name: "image.png", Mime: "image/png", Data: pngBytes(8)}}}, &ans); err != nil {
		t.Fatalf("scoped answer: %v", err)
	}
	if c := code("GET", "/api/job?id="+urlq(j.ID), nil); c != 200 {
		t.Fatalf("job of the active run: %d", c)
	}
	if c := code("POST", "/api/finish", finishReq{Job: j.ID, Run: j.Run}); c != 200 {
		t.Fatalf("scoped finish: %d", c)
	}
	// The run is over: the same token no longer reaches that job's thread,
	// references or job record.
	if c := code("GET", "/api/read?thread="+urlq(m.Thread), nil); c != 403 {
		t.Fatalf("read after the run: %d", c)
	}
	if c := code("GET", "/api/blob?thread="+urlq(m.Thread)+"&sha256="+up.SHA256, nil); c != 403 {
		t.Fatalf("blob after the run: %d", c)
	}
	if c := code("GET", "/api/job?id="+urlq(j.ID), nil); c != 404 {
		t.Fatalf("job after the run: %d", c)
	}
	r, _ := http.NewRequest("POST", ts.URL+"/api/upload", bytes.NewReader(pngBytes(3)))
	r.Header.Set("Authorization", "Bearer "+tokImager)
	r.Header.Set("Content-Type", "image/png")
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 403 {
		t.Fatalf("scoped upload: %v %v", resp, err)
	}
}

// Blob publication: a duplicate waits for the first one's directory fsync,
// and a failed fsync is never skipped by a later duplicate.
func TestBlobDurability(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	data := pngBytes(50)
	renamed, release := make(chan struct{}), make(chan struct{})
	var syncs []string
	s.blobs.hooks.afterRename = func(string) {
		close(renamed)
		<-release
	}
	s.blobs.hooks.syncDir = func(d string) error { syncs = append(syncs, d); return syncDir(d) }
	first := make(chan error, 1)
	go func() { _, err := s.Upload("tgbot", "image/png", data); first <- err }()
	<-renamed
	second := make(chan error, 1)
	go func() { _, err := s.Upload("ginarr", "image/png", data); second <- err }()
	select {
	case err := <-second:
		t.Fatalf("the duplicate returned before the directory fsync: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if n := s.n; n != 0 {
		t.Fatalf("an upload was journalled before its blob was durable: %d events", n)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if len(syncs) != 2 || syncs[0] != dir || syncs[1] != filepath.Join(dir, "blobs") {
		t.Fatalf("fsyncs: %v (want the data dir for blobs/, then blobs/ once)", syncs)
	}

	// A failed directory fsync: the upload fails, and the next duplicate
	// syncs again instead of trusting the file on disk.
	s.blobs.hooks.afterRename = nil
	fail := true
	syncs = nil
	s.blobs.hooks.syncDir = func(d string) error {
		syncs = append(syncs, d)
		if fail {
			fail = false
			return errors.New("injected fsync failure")
		}
		return syncDir(d)
	}
	other := pngBytes(60)
	if _, err := s.Upload("tgbot", "image/png", other); err == nil {
		t.Fatal("upload succeeded through a failed fsync")
	}
	n := s.n
	if _, err := s.Upload("tgbot", "image/png", other); err != nil {
		t.Fatal(err)
	}
	if len(syncs) != 2 || s.n != n+1 {
		t.Fatalf("the duplicate skipped the fsync: %v, events %d -> %d", syncs, n, s.n)
	}
	// A file from an earlier process is trusted only after fsyncs, and only
	// if its bytes are right.
	s.Close()
	r := testStore(t, dir)
	syncs = nil
	r.blobs.hooks.syncDir = func(d string) error { syncs = append(syncs, d); return syncDir(d) }
	sum := sha256Hex(other)
	os.WriteFile(r.blobPath(sum), []byte("torn"), 0o600)
	if _, err := r.Upload("ginarr", "image/png", other); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(r.blobPath(sum)); !bytes.Equal(b, other) || len(syncs) != 2 {
		t.Fatalf("a damaged blob was trusted: %q, fsyncs %v", b, syncs)
	}
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Every image run, answered or failed, leaves no session material and no
// job dir; the executor wipes leftovers when it starts.
func TestImageRunCleanup(t *testing.T) {
	_, s, w, home := imageRig(t, `echo '{"type":"thread.started","thread_id":"sess-1"}'
mkdir -p "$CODEX_HOME/sessions/2026/10/24" && echo '{}' > "$CODEX_HOME/sessions/2026/10/24/rollout-sess-1.jsonl"
`+writePNG+`
echo '{"type":"error","message":"stream disconnected"}'; exit 1`)
	up, _ := s.Upload("tgbot", "image/png", pngBytes(9))
	askImage(t, s, "tgbot", "a cat", up.SHA256)
	if _, out := runImageJob(t, s, w); out.class != "" { // the picture made it despite the error
		t.Fatalf("outcome: %+v", out)
	}
	for _, d := range []string{"sessions", "generated_images"} {
		if _, err := os.Stat(filepath.Join(home, d)); !os.IsNotExist(err) {
			t.Fatalf("%s left in the home: %v", d, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(w.cfg.State, "jobs")); len(entries) != 0 {
		t.Fatalf("job dirs left: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(home, "auth.json")); err != nil {
		t.Fatal("auth.json removed")
	}
	// A failed run without an answer cleans up too.
	w.cfg.Codex = filepath.Join(filepath.Dir(w.cfg.Codex), "fail-codex")
	os.WriteFile(w.cfg.Codex, []byte("#!/bin/sh\ncat >/dev/null\nmkdir -p \"$CODEX_HOME/sessions\"; echo x > \"$CODEX_HOME/sessions/r.jsonl\"\nexit 3\n"), 0o700)
	askImage(t, s, "tgbot", "a dog")
	if _, out := runImageJob(t, s, w); out.class != classTransient {
		t.Fatalf("failed run: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(home, "sessions")); !os.IsNotExist(err) {
		t.Fatal("sessions left after a failed run")
	}
	// Leftovers from a crashed process go when the executor starts.
	os.MkdirAll(filepath.Join(w.cfg.State, "jobs", "old", "in"), 0o700)
	os.MkdirAll(filepath.Join(home, "generated_images", "old"), 0o700)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runWorker(ctx, w.cfg, w.cli.cfg, w.log); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, e1 := os.Stat(filepath.Join(w.cfg.State, "jobs"))
		_, e2 := os.Stat(filepath.Join(home, "generated_images"))
		if os.IsNotExist(e1) && os.IsNotExist(e2) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := os.Stat(filepath.Join(home, "generated_images", "old")); !os.IsNotExist(err) {
		t.Fatal("leftover generated images survived the start")
	}
	if _, err := os.Stat(filepath.Join(w.cfg.State, "jobs", "old")); !os.IsNotExist(err) {
		t.Fatal("leftover job dir survived the start")
	}
}

// The scoped token's homes are a positive list from serve.json: a regular
// home name is refused even before the regular worker has said hello or
// bound a thread, and after a restart.
func TestScopedHomesAllowlist(t *testing.T) {
	dir := t.TempDir()
	cfg := &ServeConfig{Participants: map[string]*Participant{
		"ginarr": {TokenSHA256: sha(tokGinarr)},
		"aldaman": {TokenSHA256: sha(tokAldaman), Worker: true,
			ScopedTokens: []ScopedToken{{TokenSHA256: sha(tokImager), Scope: scopeImageWorker, Homes: []string{"codex-peerq-img"}}}},
	}}
	for round := range 2 { // fresh, then after replay of the same journal
		s := testStore(t, dir)
		ts := httptest.NewServer(newServer(cfg, s, slog.New(slog.NewTextHandler(io.Discard, nil))).handler())
		if round == 0 {
			askImage(t, s, "ginarr", "a cat")
		}
		img := newAPIClient(&ClientConfig{URL: ts.URL, Token: tokImager})
		var he *httpError
		_, err := img.post(context.Background(), "/api/claim?timeout=1s&home=codex-peerq-1&primary=1", WorkerInfo{}, nil)
		if !errors.As(err, &he) || he.code != 403 {
			t.Fatalf("round %d: claim as a regular home: %v", round, err)
		}
		_, err = img.post(context.Background(), "/api/hello", WorkerInfo{Homes: []string{"codex-peerq-img", "codex-peerq-2"}}, nil)
		if !errors.As(err, &he) || he.code != 403 {
			t.Fatalf("round %d: hello naming a regular home: %v", round, err)
		}
		if s.kindHomes["codex-peerq-1"] || len(s.hold) != 0 {
			t.Fatalf("round %d: state touched: %v %v", round, s.kindHomes, s.hold)
		}
		ts.Close()
		s.Close()
	}
}

// The claim gate: while paused nothing is handed out, a waiting claim wakes
// on resume, status shows it, and only ginarr may use it.
func TestClaimGate(t *testing.T) {
	ts, s := imageServer(t)
	ctx := context.Background()
	gin := newAPIClient(&ClientConfig{URL: ts.URL, Token: tokGinarr})
	for _, tok := range []string{tokAldaman, tokTgbot, tokImager} {
		_, err := newAPIClient(&ClientConfig{URL: ts.URL, Token: tok}).post(ctx, "/api/pause", map[string]string{}, nil)
		var he *httpError
		if !errors.As(err, &he) || he.code != 403 {
			t.Fatalf("pause by a non-ginarr token: %v", err)
		}
	}
	var p Pause
	if _, err := gin.post(ctx, "/api/pause", map[string]string{"reason": "09 install"}, &p); err != nil || p.Reason != "09 install" {
		t.Fatalf("pause: %+v %v", p, err)
	}
	ask(t, s, "")
	if j := claimNow(t, s); j != nil {
		t.Fatalf("claimed while paused: %+v", j)
	}
	var st Status
	gin.get(ctx, "/api/status", &st)
	if st.Paused == nil || st.Paused.Reason != "09 install" {
		t.Fatalf("status: %+v", st.Paused)
	}
	got := make(chan *Job, 1)
	go func() {
		j, _ := s.Claim(make(chan struct{}), ClaimIn{Worker: "aldaman"})
		got <- j
	}()
	select {
	case j := <-got:
		t.Fatalf("a waiting claim got %+v while paused", j)
	case <-time.After(100 * time.Millisecond):
	}
	var out map[string]bool
	if _, err := gin.post(ctx, "/api/resume", nil, &out); err != nil || !out["was_paused"] {
		t.Fatalf("resume: %v %v", out, err)
	}
	select {
	case j := <-got:
		if j == nil {
			t.Fatal("no job after resume")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume did not wake the waiting claim")
	}
	if st := s.Status(); st.Paused != nil {
		t.Fatal("still paused")
	}
}

// Status hands out a copy of the gate: a pause during encoding is no race.
func TestStatusPauseRace(t *testing.T) {
	s := testStore(t, t.TempDir())
	s.PauseClaims("a")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			s.PauseClaims(fmt.Sprintf("r%d", i))
		}
	}()
	for range 200 {
		st := s.Status()
		if _, err := json.Marshal(st); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}

// One image executor: at most one image_worker token; its hello ends only
// runs of its own homes, and finish/answer need a run of its homes.
func TestImageWorkerHomesOnMutations(t *testing.T) {
	dir := t.TempDir()
	tok := strings.Repeat("a", 64)
	two := `{"participants": {"ginarr": {"token_sha256": "` + tok + `"}, "aldaman": {"token_sha256": "` + tok + `", "worker": true,
		"scoped_tokens": [{"token_sha256": "` + tok + `", "scope": "image_worker", "homes": ["a"]}, {"token_sha256": "` + tok + `", "scope": "image_worker", "homes": ["b"]}]}}}`
	p := filepath.Join(dir, "two.json")
	os.WriteFile(p, []byte(two), 0o600)
	if _, err := loadServeConfig(p); err == nil {
		t.Fatal("two image_worker tokens accepted")
	}

	cfg := &ServeConfig{Participants: map[string]*Participant{
		"ginarr": {TokenSHA256: sha(tokGinarr)},
		"aldaman": {TokenSHA256: sha(tokAldaman), Worker: true,
			ScopedTokens: []ScopedToken{{TokenSHA256: sha(tokImager), Scope: scopeImageWorker, Homes: []string{"img-a", "img-b"}}}},
	}}
	s := testStore(t, t.TempDir())
	ts := httptest.NewServer(newServer(cfg, s, slog.New(slog.NewTextHandler(io.Discard, nil))).handler())
	t.Cleanup(ts.Close)
	ctx := context.Background()
	img := newAPIClient(&ClientConfig{URL: ts.URL, Token: tokImager})
	askImage(t, s, "ginarr", "one")
	askImage(t, s, "ginarr", "two")
	askImage(t, s, "ginarr", "three")
	claim := func(home string) *Job {
		j, err := s.Claim(closedChan(), ClaimIn{Worker: "aldaman", Home: home, Kinds: []string{kindImage}})
		if err != nil || j == nil {
			t.Fatalf("claim %s: %v %v", home, j, err)
		}
		return j
	}
	ja, jb, jo := claim("img-a"), claim("img-b"), claim("other")
	if _, err := img.post(ctx, "/api/hello", WorkerInfo{Homes: []string{"img-a"}, Kinds: []string{kindImage}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := s.Job(ja.ID); got.Run != "" {
		t.Fatalf("hello left its own home's run: %+v", got)
	}
	if got := s.Job(jb.ID); got.Run != jb.Run {
		t.Fatalf("hello for img-a ended img-b's run: %+v", got)
	}
	if got := s.Job(jo.ID); got.Run != jo.Run {
		t.Fatalf("hello ended a run of a home outside the token: %+v", got)
	}
	var he *httpError
	for _, path := range []string{"/api/finish", "/api/answer"} {
		_, err := img.post(ctx, path, map[string]string{"job": jo.ID, "run": jo.Run, "body": "x"}, nil)
		if !errors.As(err, &he) || he.code != 403 {
			t.Fatalf("%s for a run of another home: %v", path, err)
		}
	}
	if _, err := img.post(ctx, "/api/finish", finishReq{Job: jb.ID, Run: jb.Run}, nil); err != nil {
		t.Fatalf("finish for its own home: %v", err)
	}
}
