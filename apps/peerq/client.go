package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type apiClient struct {
	cfg  *ClientConfig
	http *http.Client
}

func newAPIClient(cfg *ClientConfig) *apiClient {
	return &apiClient{cfg: cfg, http: &http.Client{Timeout: 70 * time.Second}}
}

func urlq(s string) string { return url.QueryEscape(s) }

// do returns ok=false on 204 No Content (a long poll that timed out).
func (c *apiClient) do(ctx context.Context, method, path string, in, out any) (bool, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return false, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.cfg.URL, "/")+path, body)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return false, nil
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return false, &httpError{resp.StatusCode, strings.TrimSpace(string(msg))}
	}
	if out != nil {
		return true, json.NewDecoder(resp.Body).Decode(out)
	}
	return true, nil
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return fmt.Sprintf("%d: %s", e.code, e.msg) }

func (c *apiClient) get(ctx context.Context, path string, out any) (bool, error) {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *apiClient) post(ctx context.Context, path string, in, out any) (bool, error) {
	return c.do(ctx, http.MethodPost, path, in, out)
}

// getBytes fetches a raw body of at most max bytes (a blob).
func (c *apiClient) getBytes(ctx context.Context, path string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.cfg.URL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, &httpError{resp.StatusCode, strings.TrimSpace(string(msg))}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err == nil && int64(len(b)) > max {
		err = fmt.Errorf("%s: more than %d bytes", path, max)
	}
	return b, err
}

// upload sends a local image with POST /api/upload and returns its sha256,
// for the attachments of an ask or reply.
func (c *apiClient) upload(ctx context.Context, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	mime := sniffImage(data)
	if mime == "" {
		return "", fmt.Errorf("%s is not a PNG, JPEG or WebP file", path)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.URL, "/")+"/api/upload", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", mime)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", fmt.Errorf("upload %s: %w", path, &httpError{resp.StatusCode, strings.TrimSpace(string(msg))})
	}
	var out struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.SHA256, nil
}

// waitCmd blocks until the other side posts to thread after afterSeq, across
// server restarts, until total elapses. Exit codes: 0 got it, 2 timed out,
// 1 error or cancelled. The deadline bounds the HTTP requests and the backoff
// too, so a hung server cannot stretch the wait past total.
func waitCmd(ctx context.Context, c *apiClient, thread string, afterSeq int, total time.Duration) (int, error) {
	code, m, err := waitMessage(ctx, c, thread, afterSeq, total)
	if m != nil {
		printMessage(os.Stdout, m)
	}
	return code, err
}

// waitMessage is waitCmd without the printing: the message, on code 0.
func waitMessage(ctx context.Context, c *apiClient, thread string, afterSeq int, total time.Duration) (int, *Message, error) {
	deadline := time.Now().Add(total)
	dctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	timedOut := func() (int, *Message, error) {
		fmt.Fprintf(os.Stderr, "peerq wait: no reply in %s on %s after seq %d\n", total, thread, afterSeq)
		return 2, nil, nil
	}
	backoff := time.Second
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return timedOut()
		}
		// No point waiting out the timeout for an answer that cannot come
		// soon: the job failed, or its worker is cooling down or locked out.
		var st Status
		if _, err := c.get(dctx, "/api/status", &st); err == nil {
			if code, why := stalled(&st, thread, afterSeq, time.Now()); code != 0 {
				fmt.Fprintf(os.Stderr, "peerq wait: %s\n", why)
				return code, nil, nil
			}
		}
		poll := min(left, 20*time.Second)
		var m Message
		ok, err := c.get(dctx, fmt.Sprintf("/api/wait?thread=%s&after_seq=%d&timeout=%s", urlq(thread), afterSeq, poll), &m)
		var he *httpError
		switch {
		case errors.As(err, &he):
			return 1, nil, err // 4xx: bad thread, not a participant, closed
		case err != nil:
			if ctx.Err() != nil {
				return 1, nil, err
			}
			if dctx.Err() != nil {
				return timedOut()
			}
			select {
			case <-time.After(backoff):
			case <-dctx.Done():
				if ctx.Err() != nil {
					return 1, nil, ctx.Err()
				}
				return timedOut()
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		case ok:
			return 0, &m, nil
		}
		backoff = time.Second
	}
}

func printMessage(w io.Writer, m *Message) {
	fmt.Fprintf(w, "thread: %s\nseq: %d\nfrom: %s\nto: %s\n", m.Thread, m.Seq, m.From, m.To)
	if m.InReplyTo > 0 {
		fmt.Fprintf(w, "in_reply_to: %d\n", m.InReplyTo)
	}
	for _, a := range m.Attachments {
		fmt.Fprintf(w, "attachment: %s %s %d bytes sha256:%s\n", a.Name, a.Mime, a.Size, a.SHA256)
	}
	fmt.Fprintf(w, "created: %s\n\n%s\n", m.Created.Format(time.RFC3339), strings.TrimRight(m.Body, "\n"))
}

// --- MCP client, for ask/reply/read/inbox/close from the shell ---------------

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (t *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(r)
}

func callTool(ctx context.Context, cc *ClientConfig, name string, args map[string]any) (json.RawMessage, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "peerq-cli", Version: version}, nil)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             strings.TrimRight(cc.URL, "/") + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerTransport{cc.Token, http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}
	sess, err := client.Connect(ctx, tr, nil)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	if res.IsError {
		var parts []string
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				parts = append(parts, t.Text)
			}
		}
		return nil, errors.New(strings.Join(parts, "; "))
	}
	return json.Marshal(res.StructuredContent)
}

// executorFor picks the status entry of the executor that runs j: the one
// whose kinds name j's kind, else the regular worker. For a restricted kind
// (image) with no executor listed it returns the regular entry with own
// false: its cooldown is shared, its homes and holds are not j's.
func executorFor(st *Status, j *Job) (w *WorkerView, own bool) {
	for k, v := range st.Workers {
		if strings.HasPrefix(k, j.Worker+":") && slices.Contains(v.Kinds, j.Kind) {
			return v, true
		}
	}
	return st.Workers[j.Worker], !restrictedKinds[j.Kind]
}

// stalled says whether the answer awaited in thread can arrive soon. 1: a
// job of the thread after afterSeq failed. 3: it is pending, but its worker
// is in a rate-limit cooldown or the home it needs is held for login.
func stalled(st *Status, thread string, afterSeq int, now time.Time) (int, string) {
	for _, j := range st.Failed {
		if j.Thread == thread && j.Seq >= afterSeq {
			return 1, fmt.Sprintf("job %s failed: %s", j.ID, j.Reason)
		}
	}
	for _, j := range st.Waiting {
		if j.Thread != thread || j.Seq < afterSeq {
			continue
		}
		w, own := executorFor(st, j)
		if w == nil {
			continue
		}
		if w.CooldownUntil.After(now) {
			return 3, fmt.Sprintf("job %s waits: %s is rate-limited until %s (%s)", j.ID, j.Worker,
				w.CooldownUntil.UTC().Format(time.RFC3339), w.CooldownReason)
		}
		if !own { // no executor for its kind has said hello: only the shared cooldown is known
			continue
		}
		if why := w.Holds["all"]; why != "" {
			return 3, fmt.Sprintf("job %s waits: %s is held: %s", j.ID, j.Worker, why)
		}
		if j.Home != "" {
			if why := w.Holds[j.Home]; why != "" {
				return 3, fmt.Sprintf("job %s waits for home %s, held: %s", j.ID, j.Home, why)
			}
			continue
		}
		held := len(w.Homes) > 0
		for _, h := range w.Homes {
			held = held && w.Holds[h] != ""
		}
		if held {
			return 3, fmt.Sprintf("job %s waits: every home of %s is held", j.ID, j.Worker)
		}
	}
	return 0, ""
}
