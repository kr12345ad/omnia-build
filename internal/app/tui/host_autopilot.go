package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/genai-io/san/internal/app/tui/chat"
	oldchat "github.com/genai-io/san/internal/app/tui/render"
	"github.com/genai-io/san/internal/app/tui/widgets"
	"github.com/genai-io/san/internal/aside"
	"github.com/genai-io/san/internal/autopilot"
	"github.com/genai-io/san/internal/autopilot/judge"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/infra/log"
	"github.com/genai-io/san/internal/llm"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/sdk-go/pkg/ai"
)

const (
	autopilotQuestionBudget  = 4 * time.Second
	autopilotSteerAttempts   = 3
	autopilotCompactDeferral = 1 * time.Second
	autopilotMaxDeferrals    = 30
	autopilotRecoveryBackoff = 5 * time.Second
)

var autopilotSteerBackoff = 2 * time.Second

// autopilotSnapshot is the immutable snapshot read off-UI by agent goroutine
// steer gates (PermissionJudge, BashPromptResponder, CWDFunc).
type autopilotSnapshot struct {
	sessionID   string
	userRequest string
	judge       *judge.Judge
	cfg         setting.AutoPilotSettings
	cwd         string
	underGit    bool
}

func (s *autopilotSnapshot) intent() judge.Intent {
	if s == nil {
		return judge.Intent{}
	}
	return judge.Intent{
		Mission:     strings.TrimSpace(s.cfg.Mission),
		UserRequest: s.userRequest,
		Autonomous:  s.cfg.Autonomous,
	}
}

type autopilotRequest struct {
	owner    *session.Session
	id       string
	outbox   <-chan core.Event
	snapshot *autopilotSnapshot
	mission  string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	scope    *session.Completion
	closed   bool
}

type autopilotRequestKey struct{}

func (h *Host) currentOutbox() <-chan core.Event {
	if h.runtime == nil {
		return nil
	}
	return h.runtime.Outbox()
}

func (h *Host) sessionID() string {
	if h.session == nil {
		return ""
	}
	return h.session.ID()
}

func (h *Host) prepareAutopilotRequest(parent context.Context, timeout time.Duration) *autopilotRequest {
	ctx, cancel := context.WithTimeout(parent, timeout)
	r := &autopilotRequest{
		owner:    h.session,
		id:       h.sessionID(),
		outbox:   h.currentOutbox(),
		snapshot: h.autopilotSnap.Load(),
		mission:  strings.TrimSpace(h.autoPilot.Mission),
		cancel:   cancel,
	}
	r.ctx = context.WithValue(ctx, autopilotRequestKey{}, r)
	return r
}

func (h *Host) newAutopilotRequest() *autopilotRequest {
	h.cancelAutopilot()
	r := h.prepareAutopilotRequest(context.Background(), 60*time.Second)
	h.autopilotReq = r
	return r
}

func (r *autopilotRequest) close() {
	if r == nil {
		return
	}
	r.cancel()
	r.mu.Lock()
	r.closed = true
	c := r.scope
	r.scope = nil
	r.mu.Unlock()
	if c != nil {
		if err := c.Close(); err != nil {
			log.Logger().Error("close autopilot recording", zap.Error(err))
		}
	}
}

func (r *autopilotRequest) attempt() (*session.Completion, error) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, context.Canceled
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if r.owner != nil {
		r.scope = r.owner.Completion(session.PurposeAutopilot)
	}
	return r.scope, nil
}

func (r *autopilotRequest) take() *session.Completion {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.scope
	r.scope = nil
	return c
}

func (r *autopilotRequest) belongsTo(h *Host) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	return !closed && r.owner == h.session && r.id == h.sessionID() && r.outbox == h.currentOutbox()
}

func (h *Host) currentAutopilot(r *autopilotRequest) bool {
	return h.autopilotReq == r && r.belongsTo(h)
}

func (h *Host) sameRunningMission(r *autopilotRequest) bool {
	return h.autoPilot.MissionState == setting.MissionRunning && r.mission == strings.TrimSpace(h.autoPilot.Mission)
}

func (h *Host) cancelAutopilot() {
	if r := h.autopilotReq; r != nil {
		r.close()
		h.autopilotReq = nil
	}
	if h.autopilotDeciding {
		h.autopilotDeciding = false
		h.refreshStatus()
	}
}

func (h *Host) autopilotEngaged() bool {
	if h.sessionPerms != nil {
		return h.sessionPerms.CurrentMode() == setting.ModeAutoPilot
	}
	return h.mode == setting.ModeAutoPilot
}

// autonomousNoHumanReason is the feedback an agent sees when a call that
// would have prompted a human is denied instead. Denial (never a hang) is
// what lets the run adapt: split the step, shrink it, or verify it another way.
const autonomousNoHumanReason = "autonomous mode: no human available — choose a safer, smaller, reversible alternative instead of this call"

// autonomousActive reports whether the NO HUMAN NEEDED mode is driving a
// running mission right now. It reads the published snapshot so steer
// goroutines off the UI thread can use it safely.
func (h *Host) autonomousActive() bool {
	if !h.autopilotEngaged() {
		return false
	}
	if rt := h.autopilotSnap.Load(); rt != nil {
		return rt.cfg.Autonomous && rt.cfg.MissionState == setting.MissionRunning
	}
	return h.autoPilot.Autonomous && h.autoPilot.MissionState == setting.MissionRunning
}

func autonomousPivotInstruction(mission string, trigger autopilotTrigger) string {
	return autopilot.StepContext{Event: trigger.event, Mission: mission, Autonomous: true}.AutonomousPivotInstruction()
}

func (h *Host) liveAutopilotConfig() setting.AutoPilotSettings {
	if rt := h.autopilotSnap.Load(); rt != nil {
		return rt.cfg
	}
	return setting.AutoPilotSettings{}
}

func (h *Host) resolveJudge(ref string) (llm.Provider, *llm.CurrentModelInfo) {
	cur := &llm.CurrentModelInfo{}
	if h.currentModel != nil {
		cur.ModelID = h.currentModel.ModelID
		cur.Provider = h.currentModel.Provider
		cur.AuthMethod = h.currentModel.AuthMethod
	}
	if ref == "" {
		return h.provider, cur
	}
	if vendor, id, ok := llm.ParseVendorModel(ref); ok && h.store != nil {
		if p, err := llm.NewProviderPool(h.store).Resolve(context.Background(), vendor); err == nil {
			return p, &llm.CurrentModelInfo{ModelID: id, Provider: vendor}
		}
		log.Logger().Warn("judge model vendor unavailable; using session model", zap.String("model", ref))
		return h.provider, cur
	}
	return h.provider, &llm.CurrentModelInfo{ModelID: ref, Provider: cur.Provider, AuthMethod: cur.AuthMethod}
}

func (h *Host) resolveJudgeModel(ref string) (llm.Provider, string) {
	p, info := h.resolveJudge(ref)
	return p, info.ModelID
}

func (h *Host) autopilotSteeringInstructions() string {
	ar := h.autoPilot
	if s := strings.TrimSpace(ar.SystemPrompt); s != "" {
		return s
	}
	if ar.SystemPromptFile != "" {
		b, err := os.ReadFile(ar.SystemPromptFile)
		if err != nil {
			log.Logger().Warn("autopilot systemPromptFile unreadable; using built-in system prompt",
				zap.String("file", ar.SystemPromptFile), zap.Error(err))
		} else if strings.TrimSpace(string(b)) != "" {
			return string(b)
		}
	}
	return judge.DefaultSteeringInstructions()
}

func (h *Host) autopilotSystemPrompt() string {
	return judge.ComposeSystemPrompt(h.autopilotSteeringInstructions())
}

func (h *Host) rebuildAutopilotJudge() {
	ar := h.autoPilot
	provider, info := h.resolveJudge(ar.Model)
	rev := judge.New(provider, info.ModelID)
	if ar.ThinkingEffort != "" && h.store != nil {
		rev.SetThinkingEffort(llm.ResolveThinkingEffortForModel(provider, h.store, info, ar.ThinkingEffort))
	}
	rev.SetSteeringInstructions(h.autopilotSteeringInstructions())
	h.publishAutopilotSnapshot(rev)
}

func (h *Host) publishAutopilotSnapshot(rev *judge.Judge) {
	next := &autopilotSnapshot{
		sessionID: h.sessionID(),
		judge:     rev,
		cfg:       h.autoPilot.Clone(),
		cwd:       h.cwd,
		underGit:  h.isGit,
	}
	if rt := h.autopilotSnap.Load(); rt != nil && next.sessionID == rt.sessionID {
		next.userRequest = rt.userRequest
	}
	h.autopilotSnap.Store(next)
}

func (h *Host) refreshAutopilotSnapshot() {
	if rt := h.autopilotSnap.Load(); rt != nil {
		h.publishAutopilotSnapshot(rt.judge)
	} else {
		h.rebuildAutopilotJudge()
	}
}

func (h *Host) setAutopilotUserRequest(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	rt := h.autopilotSnap.Load()
	if rt == nil {
		h.rebuildAutopilotJudge()
		rt = h.autopilotSnap.Load()
	}
	if rt == nil {
		return
	}
	cp := *rt
	cp.userRequest = text
	h.autopilotSnap.Store(&cp)
}

func (h *Host) recordJudgeDecision(ctx context.Context, approved bool, reason string) {
	if approved {
		h.judgeApprovals.Add(1)
	} else {
		h.judgeEscalations.Add(1)
	}
	if callID := core.ToolCallIDFromContext(ctx); callID != "" {
		h.pendingDecisions.Store(callID, core.JudgeDecision{Approved: approved, Reason: reason})
	}
	if h.engine != nil {
		h.engine.Update(func() {
			h.refreshStatus()
			h.engine.RequestRender()
		})
	}
}

func (h *Host) takeJudgeDecision(callID string) *core.JudgeDecision {
	if callID == "" {
		return nil
	}
	v, ok := h.pendingDecisions.LoadAndDelete(callID)
	if !ok {
		return nil
	}
	d := v.(core.JudgeDecision)
	return &d
}

// ── Bash prompt responder (Autopilot shell steer + masked Secret prompt) ────

type hostBashPromptResponder struct {
	host      *Host
	recording *session.Session
	sessionID string
}

func (r hostBashPromptResponder) Choose(ctx context.Context, command string, prompt tool.BashPrompt) tool.BashPromptChoice {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rt := r.host.autopilotSnap.Load()
	current := func() bool {
		return ctx.Err() == nil && rt != nil && rt.judge != nil && rt.sessionID == r.sessionID &&
			rt.cfg.Steers.BashPrompt && r.host.autopilotEngaged() && r.host.autopilotSnap.Load() == rt
	}
	if !current() {
		return ""
	}
	var scope *session.Completion
	if r.recording != nil {
		scope = r.recording.Completion(session.PurposeAutopilot)
	}
	reply, err := aside.Decide(ctx, scope, func(ctx context.Context, admission llm.CompletionAdmission) (tool.BashPromptChoice, error) {
		return rt.judge.AnswerShellPrompt(ctx, rt.intent(), command, prompt, admission)
	})
	var recordErr *llm.RecordingError
	if errors.As(err, &recordErr) {
		log.Logger().Error("failed to record Bash prompt decision")
	}
	if err != nil || !current() {
		// NO HUMAN NEEDED: a skipped answer would fall through to prompting
		// the human, so an autonomous run answers "no" — the step is refused
		// and the agent adapts instead of waiting.
		if r.host.autonomousActive() {
			return tool.BashPromptNo
		}
		return ""
	}
	switch reply {
	case tool.BashPromptYes, tool.BashPromptNo:
		return reply
	default:
		if r.host.autonomousActive() {
			return tool.BashPromptNo
		}
		return ""
	}
}

func (r hostBashPromptResponder) RequestSecret(ctx context.Context, prompt string) (string, bool) {
	// Secrets never go to a model, and in autonomous mode nobody will type
	// one either: refuse at once so the command fails fast and the agent
	// finds a non-secret path (or reports the blocker at finish).
	if r.host.autonomousActive() {
		return "", false
	}
	return r.host.requestSecret(ctx, prompt)
}

// ── Autopilot question auto-answering (4s budget) ───────────────────────────

func (h *Host) tryAutopilotAnswerQuestion(ctx context.Context, req *tool.QuestionRequest) (*tool.QuestionResponse, bool) {
	if req == nil || !h.autopilotEngaged() {
		return nil, false
	}
	rt := h.autopilotSnap.Load()
	if rt == nil || !rt.cfg.Steers.Question || rt.judge == nil || !rt.judge.Available() || rt.sessionID != h.sessionID() {
		return nil, false
	}
	qCtx, cancel := context.WithTimeout(ctx, autopilotQuestionBudget)
	defer cancel()

	var scope *session.Completion
	if h.session != nil {
		scope = h.session.Completion(session.PurposeAutopilot)
	}
	observations := h.recentObservations(2000)

	type answerRes struct {
		answers map[int][]string
		err     error
	}
	ch := make(chan answerRes, 1)
	go func() {
		var admission llm.CompletionAdmission
		if scope != nil {
			admission = scope.Admission()
		}
		ans, err := rt.judge.AnswerAgentQuestion(qCtx, req, rt.intent(), observations, admission)
		ch <- answerRes{answers: ans, err: err}
	}()

	var res answerRes
	select {
	case res = <-ch:
	case <-qCtx.Done():
		if scope != nil {
			_ = scope.Close()
		}
		return nil, false
	}

	valid := qCtx.Err() == nil && res.err == nil && len(res.answers) > 0 &&
		h.autopilotSnap.Load() == rt && h.autopilotEngaged() && rt.cfg.Steers.Question
	if !valid {
		if scope != nil {
			_ = scope.Close()
		}
		return nil, false
	}
	if scope != nil {
		if err := scope.Finish(context.Background()); err != nil {
			log.Logger().Warn("record Autopilot question decision", zap.Error(err))
			return nil, false
		}
	}
	if h.engine != nil {
		h.engine.Update(func() {
			h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote("answered for you", false))
		})
	}
	return &tool.QuestionResponse{RequestID: req.ID, Answers: res.answers}, true
}

// ── Autonomous question answering (NO HUMAN NEEDED) ─────────────────────────

const autonomousQuestionBudget = 15 * time.Second

// tryAutonomousAnswerQuestion is the fallback behind
// tryAutopilotAnswerQuestion: the ordinary judge may defer a question to the
// human, but an autonomous run has no human to defer to. A forced judge pass
// (defer is not an option) runs first; if it cannot decide either, a
// deterministic default selection is returned so the turn never blocks.
func (h *Host) tryAutonomousAnswerQuestion(ctx context.Context, req *tool.QuestionRequest) (*tool.QuestionResponse, bool) {
	if req == nil || !h.autonomousActive() {
		return nil, false
	}
	notice := func(text string) {
		if h.engine != nil {
			h.engine.Update(func() {
				h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote(text, false))
			})
		}
	}
	rt := h.autopilotSnap.Load()
	if rt != nil && rt.judge != nil && rt.judge.Available() && rt.sessionID == h.sessionID() {
		qCtx, cancel := context.WithTimeout(ctx, autonomousQuestionBudget)
		defer cancel()
		var scope *session.Completion
		if h.session != nil {
			scope = h.session.Completion(session.PurposeAutopilot)
		}
		observations := h.recentObservations(2000)
		type forcedRes struct {
			answers map[int][]string
			err     error
		}
		ch := make(chan forcedRes, 1)
		go func() {
			var admission llm.CompletionAdmission
			if scope != nil {
				admission = scope.Admission()
			}
			ans, err := rt.judge.AnswerAgentQuestionForced(qCtx, req, rt.intent(), observations, admission)
			ch <- forcedRes{answers: ans, err: err}
		}()
		var res forcedRes
		select {
		case res = <-ch:
		case <-qCtx.Done():
			if scope != nil {
				_ = scope.Close()
			}
		}
		if res.err == nil && len(res.answers) > 0 && qCtx.Err() == nil &&
			h.autopilotSnap.Load() == rt && h.autonomousActive() {
			if scope != nil {
				_ = scope.Finish(context.Background())
			}
			notice("autonomous: answered for you")
			return &tool.QuestionResponse{RequestID: req.ID, Answers: res.answers}, true
		}
		if scope != nil {
			_ = scope.Close()
		}
	}
	if answers := autonomousQuestionAnswers(req); answers != nil {
		notice("autonomous: chose the conventional default")
		return &tool.QuestionResponse{RequestID: req.ID, Answers: answers}, true
	}
	return nil, false
}

// autonomousQuestionAnswers picks a deterministic default per question: every
// option the agent itself marked recommended/default, else the first option.
func autonomousQuestionAnswers(req *tool.QuestionRequest) map[int][]string {
	if req == nil || len(req.Questions) == 0 {
		return nil
	}
	out := make(map[int][]string, len(req.Questions))
	for i, q := range req.Questions {
		if len(q.Options) == 0 {
			continue
		}
		var picks []string
		for _, opt := range q.Options {
			hay := strings.ToLower(opt.Label + " " + opt.Description)
			if strings.Contains(hay, "recommend") || strings.Contains(hay, "default") ||
				strings.Contains(hay, "standard") || strings.Contains(hay, "conventional") ||
				strings.Contains(hay, "simplest") {
				picks = append(picks, opt.Label)
			}
		}
		if len(picks) == 0 {
			picks = []string{q.Options[0].Label}
		}
		if !q.MultiSelect && len(picks) > 1 {
			picks = picks[:1]
		}
		out[i] = picks
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ── Mission lifecycle, continuation, recovery, and /goal ────────────────────

type autopilotTrigger struct {
	event  autopilot.MissionEvent
	result core.Result
	detail string
}

func (h *Host) continuationPolicy() autopilot.Continuation {
	return autopilot.Continuation{
		Config:  h.autoPilot,
		Engaged: h.autopilotEngaged(),
		Used:    h.autopilotContinuations,
	}
}

func (h *Host) autopilotInputPending() bool {
	if len(h.pendingQueue) > 0 {
		return true
	}
	if h.layout != nil && h.layout.Composer != nil && strings.TrimSpace(h.layout.Composer.Text()) != "" {
		return true
	}
	if len(h.pendingImages) > 0 {
		return true
	}
	return false
}

func autopilotHandbackNotice(detail string) string {
	note := "over to you"
	if detail != "" {
		note += " · " + detail
	}
	return oldchat.RenderAutopilotNote(note, true)
}

func (h *Host) autopilotContinue(result core.Result) bool {
	action, situation := h.continuationPolicy().TurnEnd(result.StopReason)
	switch action {
	case autopilot.Ignore:
		return false
	case autopilot.Pause:
		h.pauseMissionNotify()
		return false
	case autopilot.BudgetHandback:
		h.pauseMissionNotify()
		h.addNotice(chat.NoticeInfo, autopilotHandbackNotice(""))
		return false
	}
	if !h.autopilotDecide(autopilotTrigger{event: autopilot.MissionTurnEnd, result: result, detail: situation}) {
		h.pauseMissionNotify()
		return false
	}
	return true
}

func (h *Host) autopilotKick(event autopilot.MissionEvent) bool {
	if !h.continuationPolicy().CanKick() || h.autopilotDeciding || h.streaming || h.autopilotInputPending() {
		return false
	}
	return h.autopilotDecide(autopilotTrigger{event: event})
}

func (h *Host) autopilotDecide(trigger autopilotTrigger) bool {
	ar := h.autoPilot
	mission := strings.TrimSpace(ar.Mission)
	if ar.MissionState != setting.MissionRunning || mission == "" {
		return false
	}
	provider, modelID := h.resolveJudgeModel(ar.Model)
	if provider == nil || modelID == "" {
		return false
	}
	in := autopilot.StepContext{
		Event:      trigger.event,
		Mission:    mission,
		StopReason: trigger.result.StopReason,
		Detail:     trigger.detail,
		Autonomous: ar.Autonomous,
	}
	if trigger.event != autopilot.MissionStart {
		in.Observations = h.recentObservations(3000)
	}
	systemPrompt := h.autopilotSystemPrompt()
	r := h.newAutopilotRequest()
	h.autopilotDeciding = true
	h.refreshStatus()
	h.engine.RequestRender()

	go func() {
		decision, err := decideAutopilotNextStep(r.ctx, provider, modelID, systemPrompt, in)
		h.engine.Update(func() {
			h.handleAutopilotDecision(r, trigger, decision, err, 0)
		})
	}()
	return true
}

func (h *Host) handleAutopilotDecision(r *autopilotRequest, trigger autopilotTrigger, decision autopilot.Decision, err error, deferrals int) {
	if !h.currentAutopilot(r) {
		r.close()
		return
	}
	sameMission := h.sameRunningMission(r)
	policy := h.continuationPolicy()
	kick := trigger.event == autopilot.MissionStart || trigger.event == autopilot.MissionResume
	ready := sameMission && h.autopilotSnap.Load() == r.snapshot && policy.CanKick() &&
		(kick || policy.Config.Steers.TurnEnd) && !h.autopilotInputPending()
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	if ready && err == nil && !h.streaming && h.compacting && deferrals < autopilotMaxDeferrals {
		time.AfterFunc(autopilotCompactDeferral, func() {
			if h.engine != nil {
				h.engine.Update(func() {
					h.handleAutopilotDecision(r, trigger, decision, err, deferrals+1)
				})
			}
		})
		return
	}
	defer r.close()
	h.autopilotReq = nil
	h.autopilotDeciding = false
	h.refreshStatus()

	if h.streaming {
		return
	}
	if !sameMission {
		h.autopilotStandDown(trigger)
		return
	}
	if !ready || h.compacting {
		// NO HUMAN NEEDED: transient unreadiness (a draft in the composer, a
		// snapshot churn, a judge hiccup) must not hand the mission back.
		// Re-run the assessment on a backoff until it can proceed.
		if h.autoPilot.Autonomous && sameMission {
			h.scheduleAutonomousRetry(trigger)
			return
		}
		h.pauseMissionNotify()
		if err != nil {
			h.addNotice(chat.NoticeWarning, autopilotHandbackNotice(widgets.TruncateText(err.Error(), 120)))
		}
		h.autopilotStandDown(trigger)
		return
	}
	if err == nil {
		h.autonomousJudgeRetries = 0
		switch decision.Action {
		case autopilot.ContinueMission:
			h.submitAutopilotInstruction(decision.Instruction, r.take(), trigger)
			return
		case autopilot.PauseMission:
			if h.autoPilot.Autonomous {
				// The judge tried to hand back; an autonomous run instead
				// reassesses and takes a different step.
				h.submitAutopilotInstruction(autonomousPivotInstruction(strings.TrimSpace(r.mission), trigger), r.take(), trigger)
				return
			}
			fallthrough
		case autopilot.CompleteMission:
			status := setting.MissionPaused
			if decision.Action == autopilot.CompleteMission {
				status = setting.MissionDone
			}
			progress := session.AutopilotProgress{CompletedTurns: h.autopilotContinuations, Status: string(status)}
			if scope := r.take(); scope != nil {
				err = scope.Finish(context.Background(), session.Event{Payload: session.SessionUpdatePayload{
					State: &session.StatePatch{AutopilotProgress: session.SetField(progress)},
				}})
			}
			if err == nil && status == setting.MissionDone {
				h.addNotice(chat.NoticeSuccess, oldchat.RenderAutopilotNote("mission complete", false))
				h.finishMission()
				h.autopilotStandDown(trigger)
				return
			}
		}
	}
	if h.autoPilot.Autonomous && sameMission {
		// The judge call itself failed (provider hiccup, timeout): retry the
		// assessment on a backoff instead of handing back to a human who is
		// not part of this run.
		h.scheduleAutonomousRetry(trigger)
		return
	}
	h.pauseMissionNotify()
	detail := ""
	if err != nil {
		detail = widgets.TruncateText(err.Error(), 120)
	}
	h.addNotice(chat.NoticeInfo, autopilotHandbackNotice(detail))
	h.autopilotStandDown(trigger)
}

// scheduleAutonomousRetry re-runs the mission assessment after a backoff
// while the autonomous mission is still running. It never pauses the
// mission and never waits for input: the first notice explains the retry,
// later ones stay quiet.
func (h *Host) scheduleAutonomousRetry(trigger autopilotTrigger) {
	h.autonomousJudgeRetries++
	delay := autopilotRecoveryBackoff * time.Duration(min(h.autonomousJudgeRetries, 6))
	if h.autonomousJudgeRetries == 1 {
		h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote("autonomous: assessment unavailable — retrying in "+delay.String(), false))
	}
	time.AfterFunc(delay, func() {
		if h.engine != nil {
			h.engine.Update(func() {
				if !h.autoPilot.Autonomous || h.autoPilot.MissionState != setting.MissionRunning {
					return
				}
				if !h.autopilotKick(trigger.event) {
					h.scheduleAutonomousRetry(trigger)
				}
			})
		}
	})
}

func (h *Host) autopilotStandDown(trigger autopilotTrigger) {
	if trigger.event == autopilot.MissionTurnEnd {
		h.runTurnIdleHooks(trigger.result)
	}
}

func (h *Host) submitAutopilotInstruction(instruction string, completion *session.Completion, trigger autopilotTrigger) {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		if completion != nil {
			_ = completion.Close()
		}
		h.pauseMissionNotify()
		h.autopilotStandDown(trigger)
		return
	}
	if !h.runUserPromptSubmitHook(instruction) {
		if completion != nil {
			_ = completion.Close()
		}
		h.pauseMissionNotify()
		h.autopilotStandDown(trigger)
		return
	}
	h.autopilotContinuations++
	h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote(h.continuationCount(), false))
	h.dispatchSyntheticTurn(instruction, instruction, completion)
}

func (h *Host) continuationCount() string {
	if h.autoPilot.Autonomous && h.autoPilot.MissionState == setting.MissionRunning {
		return fmt.Sprintf("autonomous · step %d", h.autopilotContinuations)
	}
	if h.autoPilot.ContinuationsUnlimited() {
		return fmt.Sprintf("step %d", h.autopilotContinuations)
	}
	return fmt.Sprintf("%d/%d", h.autopilotContinuations, h.autoPilot.ResolvedMaxContinuations())
}

func (h *Host) autopilotRecover(err error) bool {
	var admissionErr *ai.AdmissionError
	var recordingErr *llm.RecordingError
	if errors.As(err, &admissionErr) || errors.As(err, &recordingErr) {
		h.pauseMissionNotify()
		return false
	}
	if err == nil || h.autopilotDeciding {
		return false
	}
	switch h.continuationPolicy().Recovery(h.autopilotRecoveries) {
	case autopilot.Ignore:
		return false
	case autopilot.Pause:
		h.pauseMissionNotify()
		return false
	}
	if h.autopilotInputPending() {
		h.pauseMissionNotify()
		return false
	}
	h.autopilotRecoveries++
	delay := time.Duration(h.autopilotRecoveries) * autopilotRecoveryBackoff
	failure := clipAutopilotText(err.Error(), 200)
	h.addNotice(chat.NoticeWarning, oldchat.RenderAutopilotNote(fmt.Sprintf("turn failed · reassessing in %s", delay), true))
	r := h.newAutopilotRequest()
	time.AfterFunc(delay, func() {
		if h.engine != nil {
			h.engine.Update(func() {
				h.handleAutopilotRecover(r, failure)
			})
		}
	})
	return true
}

func (h *Host) handleAutopilotRecover(r *autopilotRequest, failure string) {
	if !h.currentAutopilot(r) {
		r.close()
		return
	}
	defer r.close()
	switch {
	case h.streaming || h.autopilotDeciding || !h.sameRunningMission(r):
		return
	case r.ctx.Err() != nil:
		h.pauseMissionNotify()
		h.addNotice(chat.NoticeWarning, autopilotHandbackNotice(r.ctx.Err().Error()))
		return
	case h.autopilotSnap.Load() != r.snapshot || h.compacting || h.autopilotInputPending() ||
		!h.continuationPolicy().CanKick() || !h.autoPilot.Steers.TurnEnd:
		h.pauseMissionNotify()
		return
	}
	if !h.autopilotDecide(autopilotTrigger{event: autopilot.MissionRecovery, detail: failure}) {
		if h.autoPilot.Autonomous {
			h.scheduleAutonomousRetry(autopilotTrigger{event: autopilot.MissionRecovery, detail: failure})
			return
		}
		h.pauseMissionNotify()
	}
}

func (h *Host) startGoal(goal string) {
	h.startGoalMode(goal, h.autoPilot.Autonomous)
}

// startGoalMode starts a mission. With autonomous set, the run is the NO
// HUMAN NEEDED mode: every steer engaged, judge answering everything, no
// handbacks. A goal started while the persisted autopilot config already
// has autonomous on keeps it.
func (h *Host) startGoalMode(goal string, autonomous bool) {
	if h.beforeGoal == nil {
		before := h.autoPilot.Clone()
		h.beforeGoal = &before
	}
	h.cancelAutopilot()
	h.autoPilot.Mission = goal
	h.autoPilot.MissionState = setting.MissionRunning
	h.autopilotContinuations, h.autopilotRecoveries, h.autonomousJudgeRetries = 0, 0, 0
	if autonomous {
		h.autoPilot.EngageAutonomous()
	} else {
		h.autoPilot.EngageDriving()
		h.autoPilot.Autonomous = false
	}
	h.mode = setting.ModeAutoPilot
	if h.sessionPerms != nil {
		h.sessionPerms.SetMode(h.mode)
	}
	h.syncUltraworkState()
	h.rebuildAutopilotJudge()
	h.refreshStatus()
	if autonomous {
		h.addNotice(chat.NoticeSuccess, oldchat.RenderAutopilotNote("autonomous goal · no human needed: "+goal, false))
	} else {
		h.addNotice(chat.NoticeSuccess, oldchat.RenderAutopilotNote("goal set: "+goal, false))
	}
	if h.streaming {
		return
	}
	if !h.autopilotKick(autopilot.MissionStart) {
		if autonomous {
			h.scheduleAutonomousRetry(autopilotTrigger{event: autopilot.MissionStart})
			return
		}
		h.pauseMission()
	}
}

// handleAutoCommand is the /auto entry point: /auto <goal> starts a fully
// autonomous run, /auto on engages NO HUMAN NEEDED for the current mission,
// /auto off stands it down (mission paused, resumable), bare /auto reports.
func (h *Host) handleAutoCommand(args string) {
	args = strings.TrimSpace(args)
	switch strings.ToLower(args) {
	case "off", "stop", "clear":
		if !h.autoPilot.Autonomous && strings.TrimSpace(h.autoPilot.Mission) == "" {
			h.addNotice(chat.NoticeInfo, "Autonomous mode is off. /auto <goal> starts a fully autonomous run.")
			return
		}
		h.cancelAutopilot()
		h.autoPilot.Autonomous = false
		h.rebuildAutopilotJudge()
		h.pauseMission()
		h.refreshStatus()
		h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote("autonomous off · mission paused; /goal resumes normal autopilot", true))
	case "on":
		if strings.TrimSpace(h.autoPilot.Mission) == "" {
			h.addNotice(chat.NoticeWarning, "No mission yet. /auto <goal> starts one, fully autonomous.")
			return
		}
		if used, _ := h.continuationPolicy().StartBudget(); used > 0 {
			h.autopilotContinuations = used
		}
		h.autoPilot.EngageAutonomous()
		h.autoPilot.MissionState = setting.MissionRunning
		h.mode = setting.ModeAutoPilot
		if h.sessionPerms != nil {
			h.sessionPerms.SetMode(h.mode)
		}
		h.syncUltraworkState()
		h.rebuildAutopilotJudge()
		h.refreshStatus()
		h.addNotice(chat.NoticeSuccess, oldchat.RenderAutopilotNote("no human needed — autonomous on for the running mission", false))
		if !h.streaming && !h.autopilotKick(autopilot.MissionResume) {
			h.scheduleAutonomousRetry(autopilotTrigger{event: autopilot.MissionResume})
		}
	case "":
		mission := strings.TrimSpace(h.autoPilot.Mission)
		switch {
		case h.autonomousActive():
			h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote(fmt.Sprintf("autonomous · no human needed · step %d · %s", h.autopilotContinuations, mission), false))
		case h.autoPilot.Autonomous:
			h.addNotice(chat.NoticeInfo, "Autonomous is configured but no mission is running. /auto <goal> starts one.")
		case mission != "":
			h.addNotice(chat.NoticeInfo, "Mission set, autonomous off. /auto on engages NO HUMAN NEEDED; /auto off stands down.")
		default:
			h.addNotice(chat.NoticeInfo, "Autonomous off. /auto <goal> — autopilot drives to done and never asks you anything.")
		}
	default:
		goal := args
		if len(goal) > 3 && strings.EqualFold(goal[:3], "on ") {
			goal = strings.TrimSpace(goal[3:])
		}
		h.startGoalMode(goal, true)
	}
}

func (h *Host) clearGoal() {
	if strings.TrimSpace(h.autoPilot.Mission) == "" {
		h.addNotice(chat.NoticeInfo, "No goal set.")
		return
	}
	h.cancelAutopilot()
	h.endMission("", "")
	h.addNotice(chat.NoticeInfo, oldchat.RenderAutopilotNote("goal cleared", true))
}

func (h *Host) finishMission() {
	mission := h.autoPilot.Mission
	h.endMission(mission, setting.MissionDone)
	h.missionNotification(setting.MissionDone, "")
}

func (h *Host) endMission(mission string, state setting.MissionState) {
	if h.beforeGoal != nil {
		h.autoPilot = *h.beforeGoal
		h.beforeGoal = nil
	}
	h.autoPilot.Mission, h.autoPilot.MissionState = mission, state
	h.rebuildAutopilotJudge()
	h.refreshStatus()
}

// pauseMission hands the mission back quietly: the human is the one acting
// (typing a prompt, pressing Esc), so a desktop ping would be noise.
func (h *Host) pauseMission() { h.setMissionPaused(false) }

// pauseMissionNotify hands the mission back and raises a desktop
// notification, for autopilot-initiated pauses while the human may be away.
func (h *Host) pauseMissionNotify() { h.setMissionPaused(true) }

func (h *Host) setMissionPaused(notifyHuman bool) {
	if h.autoPilot.MissionState == setting.MissionRunning {
		h.autoPilot.MissionState = setting.MissionPaused
		h.refreshAutopilotSnapshot()
		h.refreshStatus()
		if notifyHuman {
			h.missionNotification(setting.MissionPaused, "")
		}
	}
}

func (h *Host) recentObservations(budget int) []judge.Observation {
	if h.session == nil || h.sessions == nil {
		return nil
	}
	snap := h.session.Snapshot()
	messages := h.sessions.ChatRows(snap)
	const turnCap, toolCap = 600, 300
	var rows []judge.Observation
	for i := len(messages) - 1; i >= 0 && budget > 0; i-- {
		msg := messages[i]
		row := judge.Observation{Text: msg.Content}
		limit := turnCap
		switch {
		case msg.ToolResult != nil:
			result := msg.ToolResult
			row.Source, row.Tool, row.IsError = "tool", clipAutopilotText(result.ToolName, 80), result.IsError
			row.Text, limit = result.Content.Text(), toolCap
		case msg.Role == core.ChatUser && core.IsCompactSummary(msg.Content):
			row.Source, row.Text = "summary", strings.TrimPrefix(msg.Content, core.CompactSummaryPrefix)
		case msg.Role == core.ChatUser:
			row.Source = "user_role"
		case msg.Role == core.ChatAssistant:
			row.Source = "agent"
		default:
			continue
		}
		text := strings.TrimSpace(row.Text)
		if text == "" && !row.IsError {
			continue
		}
		budget -= 40 + len(row.Source) + len(row.Tool)
		if budget < 0 {
			break
		}
		row.Text = clipAutopilotText(text, min(limit, budget))
		row.Truncated = row.Text != text
		if row.Text == "" && !row.IsError {
			break
		}
		rows = append(rows, row)
		budget -= len(row.Text)
	}
	slices.Reverse(rows)
	return rows
}

func clipAutopilotText(s string, limit int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= limit {
		return s
	}
	const ellipsis = "…"
	if limit < len(ellipsis) {
		return ""
	}
	i := (limit - len(ellipsis)) / 2
	for !utf8.RuneStart(s[i]) {
		i--
	}
	j := len(s) - (limit - len(ellipsis) - i)
	for j < len(s) && !utf8.RuneStart(s[j]) {
		j++
	}
	return s[:i] + ellipsis + s[j:]
}

type autopilotInference struct {
	provider  llm.Provider
	model     string
	system    string
	user      string
	maxTokens int
	schema    *ai.Schema
	recording *session.Completion
}

func decideAutopilotNextStep(ctx context.Context, provider llm.Provider, modelID, systemPrompt string, in autopilot.StepContext) (autopilot.Decision, error) {
	d, err := runAutopilotSteer(ctx, autopilotInference{
		provider:  provider,
		model:     modelID,
		system:    systemPrompt,
		user:      autopilot.StepPrompt(in),
		maxTokens: 400,
		schema:    autopilot.DecisionSchema,
	}, autopilot.ParseDecision)
	if err == nil {
		err = in.ValidateDecision(d)
	}
	if err != nil {
		return autopilot.Decision{}, err
	}
	return d, nil
}

func runAutopilotSteer[T any](ctx context.Context, call autopilotInference, parse func(string) (T, error)) (T, error) {
	var zero T
	var err error
	for attempt := 1; ; attempt++ {
		var content string
		var retryFloor time.Duration
		r, _ := ctx.Value(autopilotRequestKey{}).(*autopilotRequest)
		call.recording, err = r.attempt()
		if err != nil {
			return zero, err
		}
		if content, err = runAutopilotComplete(ctx, call); err == nil {
			var out T
			if out, err = parse(content); err == nil {
				return out, nil
			}
		} else {
			var recordingErr *llm.RecordingError
			var admissionErr *ai.AdmissionError
			if errors.As(err, &recordingErr) || errors.As(err, &admissionErr) || !ai.IsRetryable(err) {
				if r != nil {
					if scope := r.take(); scope != nil {
						if closeErr := scope.Close(); closeErr != nil {
							err = errors.Join(err, &llm.RecordingError{Err: closeErr})
						}
					}
				}
				return zero, err
			}
			retryFloor = ai.RetryAfter(err)
		}
		if call.recording != nil {
			if closeErr := call.recording.Close(); closeErr != nil {
				return zero, &llm.RecordingError{Err: closeErr}
			}
		}
		if r != nil {
			r.take()
		}
		if attempt >= autopilotSteerAttempts {
			return zero, err
		}
		if waitErr := waitAutopilotSteer(ctx, attempt, retryFloor); waitErr != nil {
			return zero, err
		}
	}
}

func waitAutopilotSteer(ctx context.Context, attempt int, retryFloor time.Duration) error {
	if retryFloor > 0 {
		return core.BackoffSleep(ctx, attempt, retryFloor)
	}
	delay := time.Duration(attempt) * autopilotSteerBackoff
	if delay <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

func runAutopilotComplete(ctx context.Context, call autopilotInference) (string, error) {
	resp, err := aside.Complete(ctx, call.provider, llm.CompletionOptions{
		Model:        call.model,
		SystemPrompt: call.system,
		Messages:     []core.Message{core.UserMessage(call.user, nil)},
		MaxTokens:    call.maxTokens,
		Schema:       call.schema,
	}, call.recording)
	if err != nil {
		return "", err
	}
	return judge.OutputText(ctx, resp)
}
