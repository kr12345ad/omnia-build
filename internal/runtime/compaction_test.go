package runtime

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/core/system"
	"github.com/genai-io/san/internal/hook"
	"github.com/genai-io/san/internal/infra/filecache"
	"github.com/genai-io/san/internal/llm"
	"github.com/genai-io/san/internal/runtime/reminder"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool/perm"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/aitest"
)

func compactMessages() []core.Message {
	msgs := make([]core.Message, core.MinMessagesToCompact)
	for i := range msgs {
		msgs[i] = core.UserMessage("keep this request", nil)
	}
	return msgs
}

func TestCompactRequestHookAndSummary(t *testing.T) {
	driver := aitest.New(aitest.Says("  concise summary  "))
	engine := hook.NewEngine(setting.NewData(), "session", t.TempDir(), "")
	calls := 0
	engine.AddSessionFunctionHook(hook.PreCompact, "", hook.FunctionHook{Callback: func(ctx context.Context, input hook.HookInput) (hook.HookOutput, error) {
		calls++
		if input.Trigger != "manual" || input.CustomInstructions != "focus" {
			t.Fatalf("hook input: %+v", input)
		}
		if driver.Calls() != 0 {
			t.Fatal("summary ran before hook")
		}
		return hook.HookOutput{HookSpecificOutput: &hook.HookSpecificOutput{AdditionalContext: "hook guidance"}}, nil
	}})
	got := (CompactRequest{Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0), Messages: compactMessages(), SummaryFocus: "focus", PromptText: "Keep decisions intact.", PreCompact: engine.Prepare(hook.PreCompact, hook.HookInput{Trigger: "manual", CustomInstructions: "focus"}), Trigger: "manual"}).Run()
	if got.Err != nil || !strings.HasPrefix(got.Summary, "concise summary") || got.OriginalCount != core.MinMessagesToCompact || got.Trigger != "manual" || calls != 1 {
		t.Fatalf("result: %+v, hooks=%d", got, calls)
	}
	request := driver.Last()
	if request.System != "Keep decisions intact." {
		t.Fatalf("unexpected compaction system prompt: %q", request.System)
	}
	if len(request.Messages) != 1 || !strings.Contains(request.Messages[0].Text(), "Focus the summary on: focus\nhook guidance") || !strings.Contains(request.Messages[0].Text(), "keep this request") {
		t.Fatalf("request: %+v", request)
	}
}

func TestCompactRequestReusesPrefixAndFallsBackWhenTooLong(t *testing.T) {
	msgs := compactMessages()
	prefix := append([]core.Message{}, msgs...)
	prefix = append(prefix, core.UserMessage("recalled note", nil))
	tools := []core.ToolSchema{{Name: "Bash", Description: "run shell"}}

	t.Run("cached prefix", func(t *testing.T) {
		driver := aitest.New(aitest.Says("  concise summary  "))
		result := (CompactRequest{
			Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0),
			Messages: msgs, RequestMessages: prefix, SystemPrompt: "MAIN SYSTEM", Tools: tools,
			SummaryFocus: "focus", Trigger: "manual",
		}).Run()
		if result.Err != nil || !strings.HasPrefix(result.Summary, "concise summary") {
			t.Fatalf("result: %+v", result)
		}
		request := driver.Last()
		if request.System != "MAIN SYSTEM" || len(request.Tools) != len(tools) || request.CacheRetention == ai.CacheNone {
			t.Fatalf("cached compaction lost prefix: system=%q tools=%d cache=%q", request.System, len(request.Tools), request.CacheRetention)
		}
		if len(request.Messages) != len(prefix)+1 {
			t.Fatalf("messages = %d, want %d prefix + instruction", len(request.Messages), len(prefix))
		}
		for i := range prefix {
			if request.Messages[i].Text() != prefix[i].Text() {
				t.Fatalf("prefix[%d] = %q, want %q", i, request.Messages[i].Text(), prefix[i].Text())
			}
		}
		if got := request.Messages[len(prefix)].Text(); !strings.Contains(got, "Focus the summary on: focus") {
			t.Fatalf("instruction = %q", got)
		}
	})

	t.Run("context exceeded falls back", func(t *testing.T) {
		driver := aitest.New(
			aitest.Fails(&ai.Error{Kind: ai.KindContextExceeded, Status: 400, Message: "prompt is too long"}),
			aitest.Says("fallback summary"),
		)
		result := (CompactRequest{
			Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0),
			Messages: msgs, RequestMessages: prefix, SystemPrompt: "MAIN SYSTEM", Tools: tools,
		}).Run()
		if result.Err != nil || !strings.HasPrefix(result.Summary, "fallback summary") {
			t.Fatalf("result: %+v", result)
		}
		if driver.Calls() != 2 {
			t.Fatalf("calls = %d, want cached attempt plus fallback", driver.Calls())
		}
		request := driver.Last()
		if request.System != coreCompactPromptForTest() || len(request.Messages) != 1 || len(request.Tools) != 0 {
			t.Fatalf("fallback did not use flattened standalone prompt: %+v", request)
		}
		if !strings.Contains(request.Messages[0].Text(), "keep this request") {
			t.Fatalf("fallback lost conversation: %q", request.Messages[0].Text())
		}
	})
}

func coreCompactPromptForTest() string { return system.CompactPrompt() }

func TestAutoCompactionPrefixMatchesPriorRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	firstUser := core.UserMessage("first question", nil)
	firstUser.ID = core.NewMessageID()
	var firstReq *ai.Request
	var compactReq *ai.Request
	driver := aitest.New(
		func(ctx context.Context, r *ai.Request) iter.Seq2[ai.Delta, error] {
			copyReq := *r
			firstReq = &copyReq
			return aitest.Replies(ai.Response{Content: ai.TextContent("ready"), Usage: ai.Usage{Input: 2000, Output: 5}})(ctx, r)
		},
		func(ctx context.Context, r *ai.Request) iter.Seq2[ai.Delta, error] {
			copyReq := *r
			compactReq = &copyReq
			return aitest.Says("handoff")(ctx, r)
		},
		aitest.Says("continued"),
	)
	ag, gate, err := buildAgent(BuildParams{
		Provider: compactRecordingProvider{driver}, ModelID: "model", MaxTokens: 64,
		CompactionPolicy: func() core.CompactionPolicy { return core.CompactionPolicy{TokensK: 1} },
		PermissionRules: func(string, map[string]any) PermDecisionResult {
			return PermDecisionResult{Decision: perm.Reject, By: session.ByConfig}
		},
		CWD: t.TempDir(), Recording: nil,
	}, withoutOutbox())
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	ag.Append(firstUser)
	if _, err := ag.ThinkAct(t.Context()); err != nil {
		t.Fatal(err)
	}
	secondUser := core.UserMessage("second question", nil)
	secondUser.ID = core.NewMessageID()
	ag.Append(secondUser)
	if _, err := ag.ThinkAct(t.Context()); err != nil {
		t.Fatal(err)
	}
	if firstReq == nil || compactReq == nil {
		t.Fatal("missing first or compaction request")
	}
	if compactReq.System != firstReq.System || compactReq.CacheRetention == ai.CacheNone {
		t.Fatalf("compaction changed cached request fields: system=%q cache=%q", compactReq.System, compactReq.CacheRetention)
	}
	if len(compactReq.Tools) != len(firstReq.Tools) {
		t.Fatalf("compaction tools=%d want %d", len(compactReq.Tools), len(firstReq.Tools))
	}
	if len(compactReq.Messages) <= len(firstReq.Messages) {
		t.Fatalf("compaction messages=%d first=%d", len(compactReq.Messages), len(firstReq.Messages))
	}
	for i := range firstReq.Messages {
		if compactReq.Messages[i].Text() != firstReq.Messages[i].Text() || compactReq.Messages[i].Role != firstReq.Messages[i].Role {
			t.Fatalf("compaction prefix[%d] differs from prior request", i)
		}
	}
	if got := compactReq.Messages[len(compactReq.Messages)-1].Text(); !strings.Contains(got, "internal continuation briefing") {
		t.Fatalf("last compaction message is not the instruction: %q", got)
	}
}

func TestCompactRequestHookFailureIsAdvisory(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "block", true: "error"}[fail], func(t *testing.T) {
			driver := aitest.New(aitest.Says("summary"))
			engine := hook.NewEngine(setting.NewData(), "session", t.TempDir(), "")
			engine.AddSessionFunctionHook(hook.PreCompact, "", hook.FunctionHook{Callback: func(context.Context, hook.HookInput) (hook.HookOutput, error) {
				if fail {
					return hook.HookOutput{}, errors.New("hook failed")
				}
				allow := false
				return hook.HookOutput{Continue: &allow, StopReason: "advisory"}, nil
			}})
			result := (CompactRequest{Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0), Messages: compactMessages(), PreCompact: engine.Prepare(hook.PreCompact, hook.HookInput{Trigger: "manual"}), Trigger: "manual"}).Run()
			if result.Err != nil || driver.Calls() != 1 {
				t.Fatalf("result=%+v, calls=%d", result, driver.Calls())
			}
		})
	}
}

func TestCompactRequestCapturesHookAndStopsOnRecordingFailure(t *testing.T) {
	driver := aitest.New(aitest.Says("must not dispatch"))
	engine := hook.NewEngine(setting.NewData(), "original", t.TempDir(), "")
	defer engine.Shutdown()
	engine.AddSessionFunctionHook(hook.PreCompact, "", hook.FunctionHook{Callback: func(_ context.Context, input hook.HookInput) (hook.HookOutput, error) {
		if input.SessionID != "original" {
			t.Error("queued hook retargeted replacement session")
		}
		return hook.HookOutput{}, nil
	}})
	boom := errors.New("hook recording failed")
	original, replacement := 0, 0
	engine.SetCompletionRecorder(func(context.Context, hook.HookFiredAudit) error { original++; return boom })
	req := CompactRequest{Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0), Messages: compactMessages(), PreCompact: engine.Prepare(hook.PreCompact, hook.HookInput{Trigger: "manual"})}
	engine.SetSession("replacement", "")
	engine.SetCompletionRecorder(func(context.Context, hook.HookFiredAudit) error { replacement++; return nil })
	result := req.Run()
	if !errors.Is(result.Err, boom) || driver.Calls() != 0 || original != 1 || replacement != 0 {
		t.Fatalf("result=%+v model calls=%d original=%d replacement=%d", result, driver.Calls(), original, replacement)
	}
}

func TestCompactRequestFailures(t *testing.T) {
	for _, mode := range []string{"short", "empty", "provider", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			boom := errors.New("summary unavailable")
			response := ai.Response{Content: ai.TextContent("  "), StopReason: ai.StopEndTurn}
			if mode == "provider" {
				response.Err = boom
			}
			driver := aitest.New(aitest.Replies(response))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			msgs := compactMessages()
			if mode == "short" {
				msgs = nil
			}
			if mode == "cancelled" {
				cancel()
			}
			result := (CompactRequest{Ctx: ctx, Client: llm.NewClient(headlessProvider{driver}, "fake", 0), Messages: msgs}).Run()
			if result.Err == nil || result.Summary != "" {
				t.Fatalf("result: %+v", result)
			}
			switch mode {
			case "short":
				if !errors.Is(result.Err, ErrNothingToCompact) || driver.Calls() != 0 {
					t.Fatalf("short: %+v, calls=%d", result, driver.Calls())
				}
			case "provider":
				if !errors.Is(result.Err, boom) {
					t.Fatal(result.Err)
				}
			case "cancelled":
				if !errors.Is(result.Err, context.Canceled) {
					t.Fatal(result.Err)
				}
			}
		})
	}
}

type compactHooks struct {
	hook.Handler
	scheduled func(hook.EventType, hook.HookInput)
}

func (h compactHooks) ExecuteAsync(event hook.EventType, input hook.HookInput) {
	h.scheduled(event, input)
}

func TestPostCompactReseedsContext(t *testing.T) {
	for _, trigger := range []string{"manual", "auto", ""} {
		t.Run(trigger, func(t *testing.T) {
			r := reminder.NewQueue()
			memory := "old memory"
			r.Register("memory", func() string { return memory })
			r.PrepareInput(core.UserMessage("first", nil))
			r.Enqueue("obsolete notice")
			files := filecache.New()
			path := filepath.Join(t.TempDir(), "recent.go")
			if err := os.WriteFile(path, []byte("recent contents"), 0o600); err != nil {
				t.Fatal(err)
			}
			files.Touch(path)
			var order []string
			hooks := compactHooks{scheduled: func(event hook.EventType, input hook.HookInput) {
				if event != hook.PostCompact || input.Trigger == "" {
					t.Fatalf("hook: %s %+v", event, input)
				}
				order = append(order, "hook")
			}}
			count := PostCompact(core.Compacted{Trigger: trigger}, hooks, r, files, func() {
				order = append(order, "memory")
				if !r.Prepared() {
					t.Fatal("reset before memory refresh")
				}
				memory = "fresh memory"
			})
			if !reflect.DeepEqual(order, []string{"hook", "memory"}) || r.Prepared() {
				t.Fatalf("order=%v, prepared=%v", order, r.Prepared())
			}
			next := r.PrepareInput(core.UserMessage("next", nil)).Text()
			if !strings.Contains(next, "fresh memory") || strings.Contains(next, "obsolete notice") {
				t.Fatalf("next: %s", next)
			}
			if (count == 1) != (trigger == "manual") || strings.Contains(next, "recent contents") != (trigger == "manual") {
				t.Fatalf("restored=%d, next=%s", count, next)
			}
			if again := r.PrepareInput(core.UserMessage("again", nil)).Text(); again != "again" {
				t.Fatalf("repeated: %s", again)
			}
		})
	}
}

func TestRecordManualCompactionReplayAndFailure(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved", true: "closed"}[closed], func(t *testing.T) {
			fixture := mainSessionFixture(t)
			store, opened := fixture.Store, fixture.Session
			messages := compactMessages()
			for i := range messages {
				messages[i].ID = core.NewMessageID()
			}
			if err := opened.Append(t.Context(), session.Event{Payload: session.MessageAppendPayload{Messages: messages}}); err != nil {
				t.Fatal(err)
			}
			driver := aitest.New(aitest.Says("summary"))
			completion := opened.Completion(session.PurposeCompaction)
			result := (CompactRequest{Ctx: t.Context(), Client: llm.NewClient(headlessProvider{driver}, "fake", 0), Messages: messages, Completion: completion}).Run()
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			if closed {
				if err := opened.Close(); err != nil {
					t.Fatal(err)
				}
			}
			summary, info, err := RecordManualCompaction(opened, result)
			if closed {
				if !errors.Is(err, session.ErrClosed) {
					t.Fatalf("error=%v", err)
				}
				return
			}
			if err != nil || summary.ID == "" || info.SummaryMessageID != summary.ID || info.Trigger != "manual" {
				t.Fatalf("info=%+v err=%v", info, err)
			}
			if err := opened.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := store.Open(t.Context(), opened.ID())
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			history := reopened.Snapshot()
			active := history.Messages()
			if len(active) != 1 || active[0].ID != summary.ID || active[0].Text() != core.FormatCompactSummary(result.Summary) {
				t.Fatalf("active=%+v", active)
			}
			if len(history.AllMessages()) != len(messages)+1 {
				t.Fatal("compaction discarded full history")
			}
		})
	}
}
