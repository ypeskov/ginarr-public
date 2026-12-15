package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultURL = "http://127.0.0.1:7477"

type Participant struct {
	// SHA-256 of the bearer token, hex. The token itself never sits in the
	// server config.
	TokenSHA256 string `json:"token_sha256"`
	// Worker participants get a job for every message addressed to them.
	Worker bool `json:"worker,omitempty"`
	// Restrictions, enforced by the server from the token's identity
	// (docs/peerq.md, "Participants with restrictions"). Kinds: the kinds it
	// may open threads with and reply in; AskTo: whom it may open threads
	// to; MaxNewThreadsPerDay: its own daily limit instead of the global
	// one. Empty or 0: no restriction.
	Kinds               []string `json:"kinds,omitempty"`
	AskTo               []string `json:"ask_to,omitempty"`
	MaxNewThreadsPerDay int      `json:"max_new_threads_per_day,omitempty"`
	// ScopedTokens are further tokens of the same participant with less
	// power: the image executor's token is scope image_worker
	// (docs/peerq.md, "Images"), so a token its agent could read cannot
	// claim regular jobs, open threads or read anything but its own jobs.
	ScopedTokens []ScopedToken `json:"scoped_tokens,omitempty"`
}

type ScopedToken struct {
	TokenSHA256 string `json:"token_sha256"`
	Scope       string `json:"scope"`
	// Homes: the home ids this token may claim and say hello as (image_worker:
	// required). A positive list, so the token cannot pose as a regular
	// home and hold it, even before the regular worker has said hello.
	Homes []string `json:"homes,omitempty"`
}

// scopeImageWorker: claim, hello, finish and answer image jobs only; read
// only the threads of image jobs it was handed, blobs only of their
// requests; no MCP, no ask, reply, feed, inbox, status, retry or upload.
const scopeImageWorker = "image_worker"

var scopes = map[string]bool{scopeImageWorker: true}

func (p *Participant) policy() Policy {
	return Policy{Kinds: p.Kinds, AskTo: p.AskTo, MaxNewThreadsPerDay: p.MaxNewThreadsPerDay}
}

type LimitsConfig struct {
	MaxMessagesPerThread  int    `json:"max_messages_per_thread,omitempty"`
	MaxNewThreadsPerDay   int    `json:"max_new_threads_per_day,omitempty"`
	MaxBodyBytes          int    `json:"max_body_bytes,omitempty"`
	MaxAttempts           int    `json:"max_attempts,omitempty"`
	Lease                 string `json:"lease,omitempty"`
	DayZone               string `json:"day_zone,omitempty"`
	MaxStartsPerHour      int    `json:"max_starts_per_hour,omitempty"`     // negative: no window
	MaxAttachments        int    `json:"max_attachments,omitempty"`         // per worker answer
	MaxRequestAttachments int    `json:"max_request_attachments,omitempty"` // per ask or reply
	MaxAttachmentBytes    int64  `json:"max_attachment_bytes,omitempty"`
}

type ServeConfig struct {
	Listen       string                  `json:"listen"`
	Data         string                  `json:"data"`
	Participants map[string]*Participant `json:"participants"`
	Limits       LimitsConfig            `json:"limits"`
}

func (c *ServeConfig) limits() (Limits, error) {
	l := defaultLimits()
	if v := c.Limits.MaxMessagesPerThread; v > 0 {
		l.MaxMessagesPerThread = v
	}
	if v := c.Limits.MaxNewThreadsPerDay; v > 0 {
		l.MaxNewThreadsPerDay = v
	}
	if v := c.Limits.MaxBodyBytes; v > 0 {
		l.MaxBodyBytes = v
	}
	if v := c.Limits.MaxAttempts; v > 0 {
		l.MaxAttempts = v
	}
	if v := c.Limits.Lease; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return l, fmt.Errorf("limits.lease: %w", err)
		}
		if d < 5*time.Minute { // the worker keeps 3 minutes of it to stop and report
			return l, fmt.Errorf("limits.lease: %s is under 5m", d)
		}
		l.Lease = d
	}
	if v := c.Limits.MaxStartsPerHour; v != 0 {
		l.MaxStartsPerHour = max(v, 0)
	}
	if v := c.Limits.DayZone; v != "" {
		l.DayZone = v
	}
	if v := c.Limits.MaxAttachments; v > 0 {
		l.MaxAttachments = v
	}
	if v := c.Limits.MaxRequestAttachments; v > 0 {
		l.MaxRequestAttachments = v
	}
	if v := c.Limits.MaxAttachmentBytes; v > 0 {
		l.MaxAttachmentBytes = v
	}
	return l, nil
}

func loadJSON(path string, v any) error {
	b, err := os.ReadFile(expandHome(path))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func loadServeConfig(path string) (*ServeConfig, error) {
	c := &ServeConfig{Listen: "127.0.0.1:7477", Data: "~/.local/share/peerq"}
	if err := loadJSON(path, c); err != nil {
		return nil, err
	}
	c.Data = expandHome(c.Data)
	if !strings.HasPrefix(c.Listen, "127.0.0.1:") && !strings.HasPrefix(c.Listen, "[::1]:") {
		return nil, fmt.Errorf("listen %q: loopback only", c.Listen)
	}
	if len(c.Participants) < 2 {
		return nil, fmt.Errorf("%s: need at least two participants", path)
	}
	imageTokens := 0
	for name, p := range c.Participants {
		if len(p.TokenSHA256) != 64 {
			return nil, fmt.Errorf("participant %q: token_sha256 must be 64 hex chars", name)
		}
		if err := checkKinds(p.Kinds); err != nil {
			return nil, fmt.Errorf("participant %q: kinds: %w", name, err)
		}
		for _, to := range p.AskTo {
			if c.Participants[to] == nil || to == name {
				return nil, fmt.Errorf("participant %q: ask_to names %q, not another participant", name, to)
			}
		}
		if p.MaxNewThreadsPerDay < 0 {
			return nil, fmt.Errorf("participant %q: max_new_threads_per_day is negative", name)
		}
		for _, st := range p.ScopedTokens {
			if len(st.TokenSHA256) != 64 {
				return nil, fmt.Errorf("participant %q: scoped token_sha256 must be 64 hex chars", name)
			}
			if !scopes[st.Scope] {
				return nil, fmt.Errorf("participant %q: unknown token scope %q", name, st.Scope)
			}
			if st.Scope == scopeImageWorker && !p.Worker {
				return nil, fmt.Errorf("participant %q: scope %s needs a worker participant", name, st.Scope)
			}
			if st.Scope == scopeImageWorker {
				imageTokens++
			}
			if st.Scope == scopeImageWorker && len(st.Homes) == 0 {
				return nil, fmt.Errorf("participant %q: an %s token needs homes", name, st.Scope)
			}
			for _, h := range st.Homes {
				if h == "" {
					return nil, fmt.Errorf("participant %q: empty home id in a scoped token", name)
				}
			}
		}
	}
	// One image executor: the per-home checks assume a single image_worker
	// credential (Aldaman's third review).
	if imageTokens > 1 {
		return nil, fmt.Errorf("%s: %d image_worker tokens, at most one", path, imageTokens)
	}
	return c, nil
}

// identify maps a bearer token to a participant name and, for a scoped
// token, its scope and homes (empty for the participant's full token),
// comparing every hash in constant time.
func (c *ServeConfig) identify(token string) (name, scope string, homes []string, ok bool) {
	sum := sha256.Sum256([]byte(token))
	got := []byte(hex.EncodeToString(sum[:]))
	for n, p := range c.Participants {
		if subtle.ConstantTimeCompare(got, []byte(strings.ToLower(p.TokenSHA256))) == 1 {
			name, scope, homes, ok = n, "", nil, true
		}
		for _, st := range p.ScopedTokens {
			if subtle.ConstantTimeCompare(got, []byte(strings.ToLower(st.TokenSHA256))) == 1 {
				name, scope, homes, ok = n, st.Scope, st.Homes, true
			}
		}
	}
	return name, scope, homes, ok
}

// Client side: where the server is and which token to present.
type ClientConfig struct {
	URL   string
	Token string
}

func loadClientConfig() (*ClientConfig, error) {
	c := &ClientConfig{URL: os.Getenv("PEERQ_URL")}
	if c.URL == "" {
		c.URL = defaultURL
	}
	if t := os.Getenv("PEERQ_TOKEN"); t != "" {
		c.Token = t
		return c, nil
	}
	path := os.Getenv("PEERQ_TOKEN_FILE")
	if path == "" {
		path = "~/.config/peerq/token"
	}
	b, err := os.ReadFile(expandHome(path))
	if err != nil {
		return nil, fmt.Errorf("token: %w (set PEERQ_TOKEN or PEERQ_TOKEN_FILE)", err)
	}
	c.Token = strings.TrimSpace(string(b))
	return c, nil
}

func newToken() (token, sum string) {
	var b [32]byte
	rand.Read(b[:])
	token = hex.EncodeToString(b[:])
	h := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(h[:])
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}
