package main

// Client side of attachments: `peerq fetch` saves a thread's files, `peerq
// draw` asks Aldaman for a picture and saves the answer's file.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// fetchMax bounds a download; the server's own limit is 10 MiB by default.
const fetchMax = 64 << 20

// fileSafe keeps [A-Za-z0-9._-] of s, for a file name built from a thread id.
func fileSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, s)
	return strings.TrimLeft(s, ".")
}

// fetchFiles saves the attachments of thread (of message seq only, when
// seq > 0) into dir as <thread>-<seq>-<n>.<ext> and returns the paths. The
// stored names are never used for the path; each file is checked against
// its size, sha256 and magic before it is written.
func fetchFiles(ctx context.Context, c *apiClient, thread string, seq int, dir string) ([]string, error) {
	var v ThreadView
	if _, err := c.get(ctx, fmt.Sprintf("/api/read?thread=%s", urlq(thread)), &v); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var paths []string
	for _, m := range v.Messages {
		if seq > 0 && m.Seq != seq {
			continue
		}
		for i, a := range m.Attachments {
			data, err := c.getBytes(ctx, fmt.Sprintf("/api/blob?thread=%s&sha256=%s", urlq(thread), urlq(a.SHA256)), fetchMax)
			if err != nil {
				return paths, err
			}
			if err := verifyBlob(a, data, fetchMax); err != nil {
				return paths, err
			}
			p := filepath.Join(dir, fmt.Sprintf("%s-%d-%d.%s", fileSafe(thread), m.Seq, i+1, imageMimes[a.Mime]))
			if err := writeAtomic(p, data, 0o600); err != nil {
				return paths, err
			}
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// drawIn is one `peerq draw`.
type drawIn struct {
	To, Prompt, Subject, Model, Effort, Out string
	Refs                                    []string // local reference images
	Timeout                                 time.Duration
}

// drawCmd asks for a picture and waits for it. Exit codes: 0 the file is
// saved (its path on stdout), 1 error or the job failed, 2 timed out, 3
// stalled (rate limit, login), 4 the answer came without a file (its text on
// stderr: a refusal or an error).
func drawCmd(ctx context.Context, cc *ClientConfig, in drawIn) (int, error) {
	if strings.TrimSpace(in.Prompt) == "" {
		return 2, fmt.Errorf("draw: the prompt is empty")
	}
	api := newAPIClient(cc)
	var shas []string
	for _, f := range in.Refs {
		sha, err := api.upload(ctx, f)
		if err != nil {
			return 1, err
		}
		shas = append(shas, sha)
	}
	subject := in.Subject
	if subject == "" {
		subject = "draw: " + firstLine(in.Prompt, 60)
	}
	var r [8]byte
	rand.Read(r[:])
	args := map[string]any{"to": in.To, "kind": kindImage, "subject": subject, "body": in.Prompt,
		"request_id": "draw-" + hex.EncodeToString(r[:]), "model": in.Model, "effort": in.Effort}
	if len(shas) > 0 {
		args["attachments"] = shas
	}
	out, err := callTool(ctx, cc, "ask", args)
	if err != nil {
		return 1, err
	}
	var asked Message
	if err := json.Unmarshal(out, &asked); err != nil || asked.Thread == "" {
		return 1, fmt.Errorf("draw: unexpected ask result %s", out)
	}
	fmt.Fprintf(os.Stderr, "peerq draw: thread %s\n", asked.Thread)
	code, m, err := waitMessage(ctx, api, asked.Thread, asked.Seq, in.Timeout)
	if code != 0 || err != nil {
		return code, err
	}
	if len(m.Attachments) == 0 {
		fmt.Fprintln(os.Stderr, strings.TrimRight(m.Body, "\n"))
		return 4, nil
	}
	paths, err := fetchFiles(ctx, api, asked.Thread, m.Seq, in.Out)
	for _, p := range paths {
		fmt.Println(p)
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// firstLine is the first line of s, at most n runes.
func firstLine(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return strings.TrimSpace(s)
}
