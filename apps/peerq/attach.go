package main

// Attachments (docs/peerq.md, "Images"): files that ride on a message. The
// journal keeps their metadata in the message event; the bytes live
// content-addressed in <data>/blobs/<sha256>, written and fsynced before the
// event that names them, so a replayed message never points at a blob that
// was not on disk when it was acknowledged. Two ways in: the image
// executor's answer (Answer), and a participant's upload (Upload) that it
// then references from ask or reply, e.g. a draft to draw over.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Image types an attachment may have, checked against the bytes themselves.
var imageMimes = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"}

// sniffImage names the image type by its magic bytes, or "" for anything else.
func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// checkImage: a non-empty file within the size limit whose bytes are the
// image type it claims to be.
func checkImage(mime string, data []byte, max int64) error {
	if _, ok := imageMimes[mime]; !ok {
		return fmt.Errorf("%w: mime %q is not image/png, image/jpeg or image/webp", ErrInvalid, mime)
	}
	if len(data) == 0 {
		return fmt.Errorf("%w: empty file", ErrInvalid)
	}
	if int64(len(data)) > max {
		return fmt.Errorf("%w: file of %d bytes, at most %d", ErrLimit, len(data), max)
	}
	if got := sniffImage(data); got != mime {
		return fmt.Errorf("%w: the bytes are not %s (magic says %q)", ErrInvalid, mime, got)
	}
	return nil
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// cleanName keeps a display name harmless: base name only, [A-Za-z0-9._-],
// no leading dot, at most 100 bytes. Clients never use it as a path anyway.
func cleanName(name, mime string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, filepath.Base(name))
	name = strings.TrimLeft(name, ".")
	if len(name) > 100 {
		name = name[:100]
	}
	if name == "" || name == "_" {
		name = "image." + imageMimes[mime]
	}
	return name
}

func (s *Store) blobPath(sha string) string { return filepath.Join(s.dir, "blobs", sha) }

// blobState serialises blob publication. A blob counts as durable only once
// this process has fsynced its file and the blobs directory after it was in
// place; until then nobody, a duplicate upload included, may journal a
// reference to it. hooks are for tests.
type blobState struct {
	mu      sync.Mutex
	durable map[string]bool // sha256 -> synced by this process
	dirOK   bool            // blobs/ exists and its entry in the data dir is synced
	hooks   struct {
		afterRename func(sha string)   // between rename and the directory fsync
		syncDir     func(string) error // replaces syncDir
	}
}

func (s *Store) syncDir(dir string) error {
	if f := s.blobs.hooks.syncDir; f != nil {
		return f(dir)
	}
	return syncDir(dir)
}

// writeBlob makes data durable under its sha256 before it returns: temp
// file, fsync, rename, fsync of the directory, all under one mutex, so a
// concurrent duplicate waits for the first publication's directory fsync and
// a failed fsync is never skipped by a later duplicate. A file already
// there (from an earlier process) is trusted only after its bytes hash right
// and it and the directory are fsynced again.
func (s *Store) writeBlob(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	b := &s.blobs
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.durable[sha] {
		return sha, nil
	}
	dir := filepath.Join(s.dir, "blobs")
	if !b.dirOK {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if err := s.syncDir(s.dir); err != nil { // the new blobs/ entry itself
			return "", err
		}
		b.dirOK = true
	}
	path := s.blobPath(sha)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		err = f.Sync()
		f.Close()
		if err == nil {
			err = s.syncDir(dir)
		}
		if err != nil {
			return "", err
		}
		b.durable[sha] = true
		return sha, nil
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	if f := b.hooks.afterRename; f != nil {
		f(sha)
	}
	if err := s.syncDir(dir); err != nil {
		return "", err
	}
	b.durable[sha] = true
	return sha, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Upload stores an image a participant wants to reference from ask or
// reply, and records who uploaded it. Idempotent per content and uploader.
func (s *Store) Upload(who, mime string, data []byte) (Attachment, error) {
	if err := checkImage(mime, data, s.limits.MaxAttachmentBytes); err != nil {
		return Attachment{}, err
	}
	sha, err := s.writeBlob(data) // before the event, outside the lock
	if err != nil {
		return Attachment{}, err
	}
	a := Attachment{Mime: mime, Size: int64(len(data)), SHA256: sha}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := s.uploads[sha]; u != nil && u.by[who] {
		return u.meta, nil
	}
	if err := s.append(&Event{Type: evUpload, From: who, Attachments: []Attachment{a}}); err != nil {
		return Attachment{}, err
	}
	return a, nil
}

// references resolves the sha256 list of an ask or reply into attachment
// metadata. Each must be a blob who uploaded, or, in a reply, one already
// attached to a message of thread t. Caller holds s.mu.
func (s *Store) references(who string, t *Thread, shas []string) ([]Attachment, error) {
	var out []Attachment
	seen := map[string]bool{}
	for i, sha := range shas {
		if !shaRe.MatchString(sha) {
			return nil, fmt.Errorf("%w: attachment %q is not a sha256", ErrInvalid, sha)
		}
		if seen[sha] {
			return nil, fmt.Errorf("%w: attachment %s twice", ErrInvalid, sha)
		}
		seen[sha] = true
		var meta *Attachment
		if u := s.uploads[sha]; u != nil && u.by[who] {
			meta = &u.meta
		} else if t != nil {
			meta = t.attachment(sha)
		}
		if meta == nil {
			return nil, fmt.Errorf("%w: attachment %s is not a file you uploaded", ErrForbidden, sha)
		}
		a := *meta
		a.Name = fmt.Sprintf("ref-%d.%s", i+1, imageMimes[a.Mime])
		out = append(out, a)
	}
	return out, nil
}

// attachment finds a file attached to any message of the thread.
func (t *Thread) attachment(sha string) *Attachment {
	for _, m := range t.Messages {
		for i := range m.Attachments {
			if m.Attachments[i].SHA256 == sha {
				return &m.Attachments[i]
			}
		}
	}
	return nil
}

// FileIn is one file of a worker's answer, as sent: bytes, not a blob id.
type FileIn struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data []byte `json:"data"` // base64 in JSON
}

// AnswerIn is a worker's answer to its job, with files: what the image
// executor posts instead of an MCP reply.
type AnswerIn struct {
	Worker, Job, Run, Body string
	Files                  []FileIn
}

// Answer posts the worker's answer to the message of its job, with the files
// attached, and settles the job exactly like an MCP reply. It is accepted
// only for the job's active run, before any answer; the request id is the
// job id, so a repeated call after a lost response returns the first
// message. The blobs are on disk before the message event.
func (s *Store) Answer(in AnswerIn) (*Message, error) {
	if strings.TrimSpace(in.Body) == "" {
		return nil, fmt.Errorf("%w: body is required", ErrInvalid)
	}
	if len(in.Body) > s.limits.MaxBodyBytes {
		return nil, fmt.Errorf("%w: body over %d bytes", ErrLimit, s.limits.MaxBodyBytes)
	}
	if len(in.Files) > s.limits.MaxAttachments {
		return nil, fmt.Errorf("%w: %d attachments, at most %d", ErrLimit, len(in.Files), s.limits.MaxAttachments)
	}
	atts := make([]Attachment, len(in.Files))
	parts := []string{"answer", in.Job, in.Body}
	for i, f := range in.Files {
		if err := checkImage(f.Mime, f.Data, s.limits.MaxAttachmentBytes); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(f.Data)
		atts[i] = Attachment{Name: cleanName(f.Name, f.Mime), Mime: f.Mime, Size: int64(len(f.Data)), SHA256: hex.EncodeToString(sum[:])}
		parts = append(parts, atts[i].Name, atts[i].SHA256)
	}
	h := hashReq(parts...)
	// Refuse early, before writing blobs no message will name.
	s.mu.Lock()
	m, err := s.idempotent(in.Worker, in.Job, h)
	if m == nil && err == nil {
		_, _, err = s.answerTarget(in)
	}
	s.mu.Unlock()
	if m != nil || err != nil {
		return m, err
	}
	for _, f := range in.Files {
		if _, err := s.writeBlob(f.Data); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, err := s.idempotent(in.Worker, in.Job, h); m != nil || err != nil {
		return m, err
	}
	t, target, err := s.answerTarget(in)
	if err != nil {
		return nil, err
	}
	e := &Event{Type: evMessage, Thread: t.ID, Seq: t.Messages[len(t.Messages)-1].Seq + 1, From: in.Worker, To: target.From,
		Kind: t.Kind, InReplyTo: target.Seq, Body: in.Body, RequestID: in.Job, ReqHash: h, Attachments: atts}
	if err := s.append(e); err != nil {
		return nil, err
	}
	return t.Messages[len(t.Messages)-1], nil
}

// answerTarget checks that in may answer its job now. Caller holds s.mu.
func (s *Store) answerTarget(in AnswerIn) (*Thread, *Message, error) {
	j := s.jobs[in.Job]
	if j == nil || j.Worker != in.Worker {
		return nil, nil, fmt.Errorf("%w: job %q", ErrNotFound, in.Job)
	}
	if in.Run == "" || j.Run != in.Run || !j.active(s.now()) {
		return nil, nil, fmt.Errorf("%w: run %q is not the active run of %s", ErrConflict, in.Run, j.ID)
	}
	if j.State != jobRunning {
		return nil, nil, fmt.Errorf("%w: job %s is %s", ErrConflict, j.ID, j.State)
	}
	t := s.threads[j.Thread]
	if t == nil || t.Status == "closed" {
		return nil, nil, fmt.Errorf("%w: thread %s is closed", ErrConflict, j.Thread)
	}
	if len(t.Messages) >= s.limits.MaxMessagesPerThread {
		return nil, nil, fmt.Errorf("%w: %d messages in thread", ErrLimit, len(t.Messages))
	}
	target := t.message(j.Seq)
	if target == nil || target.To != in.Worker {
		return nil, nil, fmt.Errorf("%w: job %s does not answer a message to %s", ErrInvalid, j.ID, in.Worker)
	}
	for _, m := range t.Messages {
		if m.From == in.Worker && m.InReplyTo == j.Seq {
			return nil, nil, fmt.Errorf("%w: message %d already answered in seq %d", ErrConflict, j.Seq, m.Seq)
		}
	}
	return t, target, nil
}

// BlobFor finds a blob who may read and where it is. With a thread: who
// takes part in it and a message there carries the blob. Without one: who
// uploaded it, or takes part in a thread whose message carries it.
func (s *Store) BlobFor(who, thread, sha string) (Attachment, string, error) {
	if !shaRe.MatchString(sha) {
		return Attachment{}, "", fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var meta *Attachment
	switch {
	case thread != "":
		t, err := s.threadFor(thread, who)
		if err != nil {
			return Attachment{}, "", err
		}
		meta = t.attachment(sha)
	case s.uploads[sha] != nil && s.uploads[sha].by[who]:
		meta = &s.uploads[sha].meta
	default:
		for _, t := range s.threads {
			if t.has(who) {
				if meta = t.attachment(sha); meta != nil {
					break
				}
			}
		}
	}
	if meta == nil {
		return Attachment{}, "", fmt.Errorf("%w: no file %s for you", ErrNotFound, sha)
	}
	return *meta, s.blobPath(sha), nil
}

// activeImageJob is the image job of worker in thread whose run is active
// now and was claimed by one of homes: the only job an image_worker token
// may read, so a run cannot reach an earlier job's request or references
// (Aldaman's second review, 2026-10-24). Caller holds s.mu.
func (s *Store) activeImageJob(worker, thread string, homes []string) *Job {
	now := s.now()
	for _, j := range s.jobs {
		if j.Thread == thread && j.Worker == worker && j.Kind == kindImage && j.Run != "" &&
			j.active(now) && slices.Contains(homes, j.Home) {
			return j
		}
	}
	return nil
}

// ImageWorkerJob: an image_worker token sees a job only while its run is
// active in one of the token's homes.
func (s *Store) ImageWorkerJob(worker, job string, homes []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[job]; j != nil && s.activeImageJob(worker, j.Thread, homes) == j {
		return nil
	}
	return fmt.Errorf("%w: no active image run of yours for %q", ErrForbidden, job)
}

// ImageWorkerThread: an image_worker token reads a thread only while an
// image job there has an active run in one of its homes.
func (s *Store) ImageWorkerThread(worker, thread string, homes []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeImageJob(worker, thread, homes) == nil {
		return fmt.Errorf("%w: no active image run of yours in %q", ErrForbidden, thread)
	}
	return nil
}

// ImageWorkerBlob: an image_worker token reads only the reference images of
// the request of that active run.
func (s *Store) ImageWorkerBlob(worker, thread, sha string, homes []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.activeImageJob(worker, thread, homes); j != nil {
		if m := s.threads[thread].message(j.Seq); m != nil {
			for _, a := range m.Attachments {
				if a.SHA256 == sha {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("%w: not a reference image of your active image run", ErrForbidden)
}
