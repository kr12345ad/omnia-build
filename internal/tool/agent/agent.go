package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
	"github.com/genai-io/san/internal/tool/toolresult"
	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
)

// AgentTool spawns subagents to handle complex tasks.
// It implements PermissionAwareTool to require user confirmation.
type AgentTool struct {
	executor tool.AgentExecutor
}

// NewAgentTool creates a new AgentTool
func NewAgentTool() *AgentTool {
	return &AgentTool{}
}

func (t *AgentTool) Name() string { return "Agent" }
func (t *AgentTool) Description() string {
	return "Delegate an independently scoped task to a separate conversation"
}
func (t *AgentTool) Icon() string { return tool.IconAgent }

// RequiresPermission returns true - Agent always requires permission
func (t *AgentTool) RequiresPermission() bool {
	return true
}

// SetExecutor sets the agent executor
func (t *AgentTool) SetExecutor(executor tool.AgentExecutor) {
	t.executor = executor
}

// PreparePermission prepares a permission request with agent metadata
func (t *AgentTool) PreparePermission(ctx context.Context, params map[string]any, cwd string) (*perm.PermissionRequest, error) {
	agentName := tool.GetString(params, "name")

	prompt, err := tool.RequireString(params, "prompt")
	if err != nil {
		return nil, err
	}

	description := tool.GetString(params, "description")
	if description == "" {
		description = "Run agent task"
	}

	runBackground := tool.GetBool(params, "run_in_background")
	if err := validateAgentParams(params); err != nil {
		return nil, err
	}
	depth, parentAgentTaskID := agentLaunchLineage(ctx)
	if depth > tool.MaxSubagentDepth {
		return nil, fmt.Errorf("subagent nesting limit reached (max depth %d)", tool.MaxSubagentDepth)
	}

	allowTools, denyTools, err := parseAgentTools(params)
	if err != nil {
		return nil, err
	}

	// Check if executor is configured
	if t.executor == nil {
		return nil, fmt.Errorf("agent executor not configured")
	}

	resume, _ := params["_continuation"].(continuationApproval)
	if resume.TaskID != "" {
		runBackground = true
	}

	config, err := t.approvalConfig(agentName, allowTools, denyTools, resume, params, depth, parentAgentTaskID)
	if err != nil {
		return nil, err
	}
	// Determine effective model for permission display.
	effectiveModel := config.Model
	if effectiveModel == "inherit" {
		effectiveModel = ""
	}
	if effectiveModel == "" {
		effectiveModel = t.executor.ParentModelID()
	}
	if effectiveModel == "" {
		effectiveModel = "inherit"
	}

	// Build description
	displayName := displayAgentLabel(config.Name)
	desc := fmt.Sprintf("Spawn %s agent: %s", displayName, description)
	if resume.TaskID != "" {
		desc = fmt.Sprintf("Continue %s agent task %s in its original session: %s", displayName, resume.TaskID, description)
	}
	if runBackground {
		desc += " (background)"
	}

	return &perm.PermissionRequest{
		ID:          tool.GenerateRequestID(),
		ToolName:    t.Name(),
		Description: desc,
		AgentMeta: &perm.AgentMetadata{
			AgentName:      displayName,
			Description:    config.Description,
			Model:          effectiveModel,
			PermissionMode: config.PermissionMode,
			Tools:          config.Tools,
			Prompt:         prompt,
			Background:     runBackground,
		},
	}, nil
}

// approvalConfig shows the original policy on continuation. For a new worker,
// execution must receive the same policy the user was asked to approve.
func (t *AgentTool) approvalConfig(name string, allowTools, denyTools []string, resume continuationApproval, params map[string]any, depth int, parentAgentTaskID string) (tool.AgentConfigInfo, error) {
	policy, ok := t.executor.(interface {
		ContinuationConfig(string) (tool.AgentConfigInfo, error)
		PrepareAgentTools(tool.AgentExecRequest) ([]string, any, error)
	})
	if !ok {
		return tool.AgentConfigInfo{}, fmt.Errorf("executor cannot bind worker policy for approval")
	}
	if resume.TaskID != "" {
		return policy.ContinuationConfig(resume.TaskID)
	}
	info, definition, ok := t.executor.ResolveAgentSelection(name)
	if !ok {
		return info, fmt.Errorf("unknown or disabled agent: %s", name)
	}
	names, pinned, err := policy.PrepareAgentTools(tool.AgentExecRequest{Agent: name, AllowTools: allowTools, DenyTools: denyTools, ResolvedAgentConfig: definition, Depth: depth, ParentAgentTaskID: parentAgentTaskID})
	if err == nil {
		info.Tools = names
		params["_resolvedAgentConfig"] = pinned
	}
	return info, err
}

// Reject removed selectors rather than silently widening an old read-only request.
func validateAgentParams(params map[string]any) error {
	if _, exists := params["resume_task_id"]; exists {
		return fmt.Errorf("Agent creates new sessions; use SendMessage with the existing task ID for follow-up work")
	}
	for _, field := range []string{"mode", "model"} {
		if _, exists := params[field]; exists {
			return fmt.Errorf("Agent does not accept %q; worker configuration comes from session settings or its definition", field)
		}
	}
	return nil
}

// ExecuteApproved executes the agent after user approval
func (t *AgentTool) ExecuteApproved(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	return t.execute(ctx, params, cwd)
}

// Execute implements the Tool interface
func (t *AgentTool) Execute(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	return t.execute(ctx, params, cwd)
}

// execute is the internal implementation shared by main and nested
// subagents. Depth is derived from the caller's lineage and capped at
// tool.MaxSubagentDepth; at the limit the tool is removed and denied.
func (t *AgentTool) execute(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	start := time.Now()

	agentName := tool.GetString(params, "name")

	prompt := tool.GetString(params, "prompt")
	if prompt == "" {
		return toolresult.NewErrorResult(t.Name(), "prompt is required")
	}

	description := tool.GetString(params, "description")
	runBackground := tool.GetBool(params, "run_in_background")
	if err := validateAgentParams(params); err != nil {
		return toolresult.NewErrorResult(t.Name(), err.Error())
	}

	allowTools, denyTools, err := parseAgentTools(params)
	if err != nil {
		return toolresult.NewErrorResult(t.Name(), err.Error())
	}
	depth, parentAgentTaskID := agentLaunchLineage(ctx)
	if depth > tool.MaxSubagentDepth {
		return toolresult.NewErrorResult(t.Name(), fmt.Sprintf("subagent nesting limit reached (max depth %d)", tool.MaxSubagentDepth))
	}

	var onActivity tool.ActivityFunc
	if cb, ok := params["_onActivity"].(tool.ActivityFunc); ok {
		onActivity = cb
	}
	var onQuestion tool.AskQuestionFunc
	if cb, ok := params["_onQuestion"].(tool.AskQuestionFunc); ok {
		onQuestion = cb
	}

	// Step budgets come from an explicit agent definition only (default:
	// unlimited). Ignore legacy model-supplied max_steps so a worker cannot
	// cap itself and fail mid-task.

	// Check executor
	if t.executor == nil {
		return toolresult.NewErrorResult(t.Name(), "agent executor not configured")
	}

	// Ultrawork mode caps new subagents at 8 per user task. Continuations
	// (SendMessage) are follow-ups on existing workers and do not count.
	ultrawork := tool.UltraworkFromContext(ctx)
	resume, _ := params["_continuation"].(continuationApproval)
	reserved := false
	if resume.TaskID == "" {
		managed, ok := ultrawork.ReserveLaunch()
		if !ok {
			return toolresult.NewErrorResult(t.Name(), fmt.Sprintf("ultrawork mode allows at most %d new subagents per task; use SendMessage to follow up with an existing subagent.", tool.UltraworkMaxSubagents))
		}
		reserved = managed
	}
	keepLaunch := false
	defer func() {
		if reserved && !keepLaunch {
			ultrawork.ReleaseLaunch()
		}
	}()

	resolvedAgentConfig, _ := params["_resolvedAgentConfig"]
	// New work receives a self-contained brief.
	req := tool.AgentExecRequest{
		AllowTools:          allowTools,
		DenyTools:           denyTools,
		ParentToolCallID:    core.ToolCallIDFromContext(ctx),
		ParentAgentTaskID:   parentAgentTaskID,
		Depth:               depth,
		Agent:               agentName,
		ResolvedAgentConfig: resolvedAgentConfig,
		Prompt:              prompt,
		Description:         description,
		Background:          runBackground,
		OnIdentity: func(identity toolresult.AgentIdentity) {
			sdkagent.Report(ctx, sdkagent.Result{Details: toolresult.AgentDetails{Identity: identity}})
		},
		OnActivity: onActivity,
		OnQuestion: onQuestion,
	}

	// Handle background execution
	if runBackground {
		taskInfo, err := t.executor.RunBackground(req)
		if err != nil {
			return toolresult.NewErrorResult(t.Name(), fmt.Sprintf("failed to start background agent: %v", err))
		}
		keepLaunch = true

		output := fmt.Sprintf("Agent started in background.\nTask ID: %s\nDescription: %s", taskInfo.TaskID, description)
		duration := time.Since(start)
		return toolresult.ToolResult{
			Success: true,
			Details: toolresult.AgentDetails{TaskID: taskInfo.TaskID, Identity: taskInfo.Identity},
			Output:  output + tool.BackgroundLaunchSuffix,
			HookResponse: map[string]any{
				"backgroundTask": map[string]any{
					"taskId":      taskInfo.TaskID,
					"agentName":   agentName,
					"description": description,
					"outputFile":  taskInfo.OutputFile,
					"toolName":    t.Name(),
				},
			},
			Metadata: toolresult.ResultMetadata{
				Title:    t.Name(),
				Icon:     t.Icon(),
				Subtitle: fmt.Sprintf("[background] %s: %s", displayAgentLabel(agentName), taskInfo.TaskID),
				Duration: duration,
			},
		}
	}

	// Foreground execution
	result, err := t.executor.Run(ctx, req)
	if err != nil && result == nil {
		return toolresult.NewErrorResult(t.Name(), fmt.Sprintf("agent execution failed: %v", err))
	}
	if result == nil {
		return toolresult.NewErrorResult(t.Name(), "agent returned no result")
	}
	keepLaunch = true
	if err != nil {
		result.Success = false
		if result.Error == "" {
			result.Error = err.Error()
		}
	}

	duration := time.Since(start)

	displayName := displayAgentLabel(agentName)
	agentDuration := result.Duration
	if agentDuration == 0 {
		agentDuration = duration
	}
	status := "finished"
	if !result.Success {
		status = "failed"
	}
	return toolresult.ToolResult{
		Success:      result.Success,
		Output:       formatForegroundAgentResult(result),
		Error:        result.Error,
		HookResponse: buildAgentHookResponse(result, agentName, prompt),
		Details: toolresult.AgentDetails{
			Response: &result.Content,
			Identity: result.Identity,
			Model:    result.Model, ToolUses: result.ToolUses,
			InputTokens: result.TotalInputTokens, OutputTokens: result.TotalOutputTokens,
			Duration: agentDuration, Activity: result.Activity, Error: result.Error,
			Stopped: errors.Is(err, context.Canceled),
		},
		Metadata: toolresult.ResultMetadata{
			Title:    t.Name(),
			Icon:     t.Icon(),
			Subtitle: fmt.Sprintf("%s: %s (%d steps)", displayName, status, result.StepCount),
			Duration: duration,
		},
	}
}

// agentLaunchLineage computes the new agent's depth and parent task ID from
// the caller's lineage. Main launches depth 1; a nested worker's child gets
// depth+1 and links to the worker's task ID.
func agentLaunchLineage(ctx context.Context) (depth int, parentAgentTaskID string) {
	if lineage, ok := tool.AgentLineageFromContext(ctx); ok {
		return lineage.Depth + 1, lineage.TaskID
	}
	return 1, ""
}

func displayAgentLabel(name string) string {
	if name != "" {
		return name
	}
	return "Agent"
}

// buildAgentHookResponse creates a structured response for PostToolUse hooks.
func buildAgentHookResponse(result *tool.AgentExecResult, agentName, prompt string) map[string]any {
	status := "completed"
	if !result.Success {
		status = "error"
	}

	return map[string]any{
		"agentId":           result.AgentID,
		"agentName":         agentName,
		"outputFile":        result.OutputFile,
		"content":           result.Content,
		"status":            status,
		"prompt":            prompt,
		"totalDurationMs":   result.Duration.Milliseconds(),
		"totalToolUseCount": result.ToolUses,
		"usage": map[string]any{
			"total_input_tokens":  result.TotalInputTokens,
			"total_output_tokens": result.TotalOutputTokens,
		},
	}
}

func init() {
	tool.Register(NewAgentTool())
}
