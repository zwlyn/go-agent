// RolloverLiveBench measures whether a live model can recover planted facts
// after real multi-segment context rollover. Each generation is one live model
// turn followed by Controller.Rollover + Resume; probes are then answered by
// the live model from the compressed continuation context (including the
// host handoff, root anchors, durable constraint ledger and continuation
// recall). The default -offline mode uses a deterministic provider that only
// answers a probe when the expected fact is actually present in the messages
// sent to the model, so the harness itself is regression-tested without keys.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	_ "reasonix/internal/model/openai"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
)

const defaultModel = "deepseek-v4-flash"
const defaultBaseURL = "https://api.deepseek.com"

type options struct {
	Segments    int
	FillerBytes int
	Model       string
	WorkDir     string
}

type probeResult struct {
	Fact     string `json:"fact"`
	Expected string `json:"expected"`
	Answer   string `json:"answer"`
	OK       bool   `json:"ok"`
}

type report struct {
	Mode        string        `json:"mode"`
	Model       string        `json:"model"`
	Segments    int           `json:"segments"`
	FillerBytes int           `json:"filler_bytes"`
	Hits        int           `json:"hits"`
	Total       int           `json:"total"`
	ElapsedMS   int64         `json:"elapsed_ms"`
	SessionDir  string        `json:"session_dir"`
	SessionID   string        `json:"session_id"`
	Probes      []probeResult `json:"probes"`
}

var scopePattern = regexp.MustCompile(`SCOPE_(\d{3})`)

func factValues(i int) (string, string) {
	return fmt.Sprintf("SCOPE_%03d", i), fmt.Sprintf("VALUE_%03d_Z9", i)
}

func fillerText(bytes int) string {
	if bytes <= 0 {
		return ""
	}
	unit := "unrelated filler paragraph. "
	return strings.Repeat(unit, bytes/len(unit)+1)[:bytes]
}

// offlineProvider answers probes only from facts present in the request
// messages. It is deliberately unable to recall from its own memory, so a
// missing rollover injection becomes a benchmark miss.
type offlineProvider struct{}

func (offlineProvider) Name() string { return "rollover-live-offline" }

func (offlineProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	answer := "ACK"
	if matches := scopePattern.FindAllStringSubmatch(lastUserText(req.Messages), -1); len(matches) > 0 {
		m := matches[len(matches)-1]
		needle := fmt.Sprintf("VALUE_%s_Z9", m[1])
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, needle) {
				answer = needle
				break
			}
		}
	}
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: answer}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

func lastUserText(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == provider.RoleUser && !msgs[i].HostAuthored {
			return msgs[i].Content
		}
	}
	return ""
}

func runBenchmark(ctx context.Context, p provider.Provider, mode string, opts options) (*report, error) {
	if opts.Segments < 1 {
		return nil, fmt.Errorf("segments must be >= 1")
	}
	if opts.WorkDir == "" {
		dir, err := os.MkdirTemp("", "reasonix-rollover-live-*")
		if err != nil {
			return nil, err
		}
		opts.WorkDir = dir
	}
	if err := os.MkdirAll(opts.WorkDir, 0o700); err != nil {
		return nil, err
	}
	sess := sessionstore.NewSession("You are a terse coding agent. Answer from the conversation only.")
	ag := agent.New(p, tool.NewRegistry(), sess, agent.Options{
		SessionPath: filepath.Join(opts.WorkDir, "session.jsonl"),
		MaxSteps:    1,
	}, event.Discard)
	c := control.New(control.Options{
		Runner: ag, Executor: ag, Sink: event.Discard,
		Label: "rollover-live", SessionDir: opts.WorkDir,
		ModelRef: "benchmark/" + opts.Model,
	})
	c.SetFreshSessionPath(filepath.Join(opts.WorkDir, "session.jsonl"))
	defer c.Close()

	started := time.Now()
	filler := fillerText(opts.FillerBytes)
	for seg := 1; seg <= opts.Segments; seg++ {
		fact, value := factValues(seg)
		prompt := fmt.Sprintf("Segment %d. Remember this exact mapping: %s is assigned %s. Keep it available for later questions. Filler context: %s", seg, fact, value, filler)
		if err := c.Run(ctx, prompt); err != nil {
			return nil, fmt.Errorf("segment %d turn: %w", seg, err)
		}
		if seg < opts.Segments {
			path, err := c.Rollover()
			if err != nil {
				return nil, fmt.Errorf("segment %d rollover: %w", seg, err)
			}
			child, err := sessionstore.LoadSession(path)
			if err != nil {
				return nil, fmt.Errorf("segment %d load child: %w", seg, err)
			}
			if err := c.Resume(child, path); err != nil {
				return nil, fmt.Errorf("segment %d resume child: %w", seg, err)
			}
		}
	}

	rep := &report{
		Mode: mode, Model: opts.Model, Segments: opts.Segments, FillerBytes: opts.FillerBytes,
		Total: opts.Segments, SessionDir: opts.WorkDir,
		SessionID: sessionstore.BranchID(c.SessionPath()),
	}
	for seg := 1; seg <= opts.Segments; seg++ {
		fact, expected := factValues(seg)
		question := fmt.Sprintf("What value is assigned to business field %s? Reply with just the value.", fact)
		if err := c.Run(ctx, question); err != nil {
			return nil, fmt.Errorf("probe %s: %w", fact, err)
		}
		answer := lastAssistantContent(ag.Session().Messages)
		ok := strings.Contains(strings.ToUpper(answer), strings.ToUpper(expected))
		if ok {
			rep.Hits++
		}
		rep.Probes = append(rep.Probes, probeResult{Fact: fact, Expected: expected, Answer: answer, OK: ok})
	}
	rep.ElapsedMS = time.Since(started).Milliseconds()
	return rep, nil
}

func lastAssistantContent(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == provider.RoleAssistant && strings.TrimSpace(msgs[i].Content) != "" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}

func main() {
	segments := flag.Int("segments", 4, "work generations followed by rollover")
	fillerBytes := flag.Int("filler-bytes", 4000, "filler bytes appended to each segment prompt")
	model := flag.String("model", defaultModel, "live model name")
	baseURL := flag.String("base-url", defaultBaseURL, "live OpenAI-compatible base URL")
	offline := flag.Bool("offline", false, "use the deterministic offline provider (no API key)")
	out := flag.String("out", "", "write the JSON report here")
	workDir := flag.String("workdir", "", "keep session files in this directory (default temp)")
	flag.Parse()

	opts := options{Segments: *segments, FillerBytes: *fillerBytes, Model: *model, WorkDir: *workDir}
	var (
		p    provider.Provider
		mode string
	)
	if *offline {
		p = offlineProvider{}
		mode = "offline"
	} else {
		key := os.Getenv("DEEPSEEK_API_KEY")
		if key == "" {
			fmt.Fprintln(os.Stderr, "DEEPSEEK_API_KEY is required unless -offline is set")
			os.Exit(1)
		}
		var err error
		p, err = provider.New("openai", provider.Config{Name: "rollover-live", BaseURL: *baseURL, Model: *model, APIKey: key})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		mode = "live"
	}
	rep, err := runBenchmark(context.Background(), p, mode, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	raw, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(raw))
	if *out != "" {
		if err := os.WriteFile(*out, append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if rep.Hits != rep.Total {
		os.Exit(2)
	}
}
