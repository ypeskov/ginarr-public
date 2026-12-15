// Command peerq is the message queue between Ginarr and Aldaman: an MCP
// server that keeps the exchange history (serve), the job runner on the
// advisor's side (worker), a notifier (notify), a Claude Code channel
// (channel), and small clients (wait, ask, reply, read, inbox, close, status,
// retry, fetch, draw, token). See docs/peerq.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// version is stamped by build.sh from git: 0.1.<commits touching peerq>+<sha>[.dirty].
var version = "dev"

const usage = `usage: peerq <command> [flags]

  serve   [-config ~/.config/peerq/serve.json] [-check]
                                                  run the queue server (-check: validate the config)
  worker  [-config ~/.config/peerq/worker.json]   run jobs for this participant
  notify  [-config ~/.config/peerq/notify.json]   run a command per message: waiting in a thread
                                                  the other side opened (inbox mode) or sent
                                                  either way (feed mode)
  channel                                         Claude Code channel on stdio: pushes Aldaman's
                                                  threads into the main Ginarr session
  wait    <thread> [-after-seq N] [-timeout 30m]  block until the other side posts;
                                                  exit 0 reply, 1 error or job failed,
                                                  2 timed out, 3 stalled (rate limit, login)
  ask     -to NAME -subject S [-kind K] [-request-id ID] [-model M] [-effort E] [-priority high]
          [-attach FILE]... < body
  reply   <thread> [-in-reply-to N] [-request-id ID] [-model M] [-effort E] [-priority high]
          [-attach FILE]... < body
  read    <thread> [-after-seq N] [-limit N] [-json]
  fetch   <thread> [-seq N] -out DIR                save the thread's attachments, print the paths
  draw    [-out DIR] [-timeout 10m] [-model M] [-effort E] [-subject S] [-ref FILE]... "<prompt>"
                                                  ask aldaman for a picture (prompt from stdin
                                                  when not given), save it, print its path;
                                                  exit 0 saved, 1 error or job failed, 2 timed
                                                  out, 3 stalled, 4 answer without a file
  inbox | status
  close   <thread>
  retry   <job>                                   requeue a failed job
  pause   [-reason R] | resume                    close / open the claim gate (ginarr only;
                                                  running jobs go on; a server restart opens it)
  token                                           new token and its sha256
  version

Clients find the server via PEERQ_URL (default ` + defaultURL + `) and the
token via PEERQ_TOKEN or the file PEERQ_TOKEN_FILE (default ~/.config/peerq/token).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code, err := run(ctx, os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "peerq:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(ctx context.Context, cmd string, args []string) (int, error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	switch cmd {
	case "serve":
		path := fs.String("config", "~/.config/peerq/serve.json", "server config")
		check := fs.Bool("check", false, "only validate the config and exit")
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		cfg, err := loadServeConfig(*path)
		if err != nil {
			return 1, err
		}
		if *check {
			if _, err := cfg.limits(); err != nil {
				return 1, err
			}
			fmt.Println("config ok")
			return 0, nil
		}
		return 0, serve(ctx, cfg, log)

	case "worker":
		path := fs.String("config", "~/.config/peerq/worker.json", "worker config")
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		cfg, err := loadWorkerConfig(*path)
		if err != nil {
			return 1, err
		}
		cc, err := loadClientConfig()
		if err != nil {
			return 1, err
		}
		return 0, runWorker(ctx, cfg, cc, log)

	case "notify":
		path := fs.String("config", "~/.config/peerq/notify.json", "notify config")
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		cfg, err := loadNotifyConfig(*path)
		if err != nil {
			return 1, err
		}
		cc, err := loadClientConfig()
		if err != nil {
			return 1, err
		}
		return 0, runNotify(ctx, cfg, cc, log)

	case "channel":
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		return 0, channelCmd(ctx, log)

	case "token":
		t, sum := newToken()
		fmt.Printf("token:        %s\ntoken_sha256: %s\n", t, sum)
		return 0, nil

	case "version":
		fmt.Println(version)
		return 0, nil
	}

	cc, err := loadClientConfig()
	if err != nil {
		return 1, err
	}
	api := newAPIClient(cc)
	switch cmd {
	case "wait":
		after := fs.Int("after-seq", 1, "only messages after this seq")
		timeout := fs.Duration("timeout", 30*time.Minute, "give up after")
		thread, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		return waitCmd(ctx, api, thread, *after, *timeout)

	case "ask":
		to := fs.String("to", "", "recipient")
		subject := fs.String("subject", "", "subject")
		kind := fs.String("kind", "question", "review, bug, idea, question, research or image")
		reqID := fs.String("request-id", "", "idempotency key")
		model := fs.String("model", "", "model for the answering agent (default: the worker's)")
		effort := fs.String("effort", "", "reasoning effort for the answering agent (default: the worker's)")
		priority := fs.String("priority", "", "high or normal (default): order among waiting jobs")
		var attach listFlag
		fs.Var(&attach, "attach", "an image to attach (repeatable): uploaded, then referenced")
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		body, err := readBody()
		if err != nil {
			return 1, err
		}
		a := map[string]any{"to": *to, "subject": *subject, "kind": *kind,
			"body": body, "request_id": *reqID, "model": *model, "effort": *effort, "priority": *priority}
		if err := uploadAll(ctx, api, attach, a); err != nil {
			return 1, err
		}
		return printTool(ctx, cc, "ask", a)

	case "reply":
		inReplyTo := fs.Int("in-reply-to", 0, "seq answered (default last)")
		reqID := fs.String("request-id", "", "idempotency key")
		model := fs.String("model", "", "model for the answering agent (default: the worker's)")
		effort := fs.String("effort", "", "reasoning effort for the answering agent (default: the worker's)")
		priority := fs.String("priority", "", "high or normal (default): order among waiting jobs")
		var attach listFlag
		fs.Var(&attach, "attach", "an image to attach (repeatable): uploaded, then referenced")
		thread, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		body, err := readBody()
		if err != nil {
			return 1, err
		}
		a := map[string]any{"thread": thread, "in_reply_to": *inReplyTo,
			"body": body, "request_id": *reqID, "model": *model, "effort": *effort, "priority": *priority}
		if err := uploadAll(ctx, api, attach, a); err != nil {
			return 1, err
		}
		return printTool(ctx, cc, "reply", a)

	case "fetch":
		seq := fs.Int("seq", 0, "only this message's attachments (default all)")
		out := fs.String("out", "", "directory to save into (created)")
		thread, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		if *out == "" {
			return 2, fmt.Errorf("fetch: -out DIR is required")
		}
		paths, err := fetchFiles(ctx, api, thread, *seq, *out)
		for _, p := range paths {
			fmt.Println(p)
		}
		if err != nil {
			return 1, err
		}
		return 0, nil

	case "draw":
		in := drawIn{To: "aldaman"}
		fs.StringVar(&in.Out, "out", ".", "directory to save the picture into")
		fs.DurationVar(&in.Timeout, "timeout", 10*time.Minute, "give up after")
		fs.StringVar(&in.Model, "model", "", "model for the drawing agent (default: the executor's)")
		fs.StringVar(&in.Effort, "effort", "", "reasoning effort (default: the executor's, low)")
		fs.StringVar(&in.Subject, "subject", "", "subject (default: draw: <start of the prompt>)")
		fs.StringVar(&in.To, "to", "aldaman", "who draws")
		var refs listFlag
		fs.Var(&refs, "ref", "a reference image (repeatable): a draft to use whole or in parts")
		rest := args
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			in.Prompt, rest = args[0], args[1:]
		}
		if err := fs.Parse(rest); err != nil {
			return 2, nil
		}
		if in.Prompt == "" && fs.NArg() > 0 {
			in.Prompt = strings.Join(fs.Args(), " ")
		}
		if in.Prompt == "" {
			body, err := readBody()
			if err != nil {
				return 1, err
			}
			in.Prompt = body
		}
		in.Refs = refs
		return drawCmd(ctx, cc, in)

	case "read":
		after := fs.Int("after-seq", 0, "only messages after this seq")
		limit := fs.Int("limit", 0, "at most N messages")
		asJSON := fs.Bool("json", false, "print the thread as JSON")
		thread, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		var v ThreadView
		if _, err := api.get(ctx, fmt.Sprintf("/api/read?thread=%s&after_seq=%d&limit=%d", urlq(thread), *after, *limit), &v); err != nil {
			return 1, err
		}
		if *asJSON {
			return 0, printJSON(v)
		}
		fmt.Printf("# %s\n%s · %s · %s → %s\n", v.Subject, v.ID, v.Status, v.Author, v.Peer)
		for _, m := range v.Messages {
			fmt.Println("\n---")
			printMessage(os.Stdout, m)
		}
		return 0, nil

	case "inbox":
		return printTool(ctx, cc, "inbox", map[string]any{})

	case "close":
		thread, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		return printTool(ctx, cc, "close", map[string]any{"thread": thread})

	case "status":
		var st Status
		if _, err := api.get(ctx, "/api/status", &st); err != nil {
			return 1, err
		}
		return 0, printJSON(st)

	case "pause":
		reason := fs.String("reason", "", "shown in status")
		if err := fs.Parse(args); err != nil {
			return 2, nil
		}
		var p Pause
		if _, err := api.post(ctx, "/api/pause", map[string]string{"reason": *reason}, &p); err != nil {
			return 1, err
		}
		return 0, printJSON(p)

	case "resume":
		var out map[string]bool
		if _, err := api.post(ctx, "/api/resume", nil, &out); err != nil {
			return 1, err
		}
		return 0, printJSON(out)

	case "retry":
		job, err := posArg(fs, args)
		if err != nil {
			return 2, err
		}
		var j Job
		if _, err := api.post(ctx, "/api/retry?job="+urlq(job), nil, &j); err != nil {
			return 1, err
		}
		return 0, printJSON(j)
	}
	fmt.Fprint(os.Stderr, usage)
	return 2, fmt.Errorf("unknown command %q", cmd)
}

// posArg takes one positional argument, which may come before the flags.
func posArg(fs *flag.FlagSet, args []string) (string, error) {
	var pos string
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		pos, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if pos == "" && fs.NArg() > 0 {
		pos = fs.Arg(0)
	}
	if pos == "" {
		return "", fmt.Errorf("%s: missing argument", fs.Name())
	}
	return pos, nil
}

// listFlag collects a repeatable flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// uploadAll uploads each file and puts their sha256 into args["attachments"].
func uploadAll(ctx context.Context, api *apiClient, files []string, args map[string]any) error {
	var shas []string
	for _, f := range files {
		sha, err := api.upload(ctx, f)
		if err != nil {
			return err
		}
		shas = append(shas, sha)
	}
	if len(shas) > 0 {
		args["attachments"] = shas
	}
	return nil
}

func readBody() (string, error) {
	b, err := os.ReadFile("/dev/stdin")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func printTool(ctx context.Context, cc *ClientConfig, name string, args map[string]any) (int, error) {
	out, err := callTool(ctx, cc, name, args)
	if err != nil {
		return 1, err
	}
	var v any
	json.Unmarshal(out, &v)
	return 0, printJSON(v)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
