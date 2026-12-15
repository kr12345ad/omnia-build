package fs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/genai-io/san/internal/infra/atomicfile"
	"github.com/genai-io/san/internal/patch"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/genai-io/san/internal/verify"
)

const IconPatch = "🩹"

// PatchTool applies line-anchored hunks to one or more files atomically. Every
// anchor is validated against current content and every file is staged in
// memory before the first write; an optional verification step runs in the
// same tool call after the patch commits.
type PatchTool struct{}

type patchRequest struct {
	files  []patch.FilePatch
	verify *verify.VerifyPlan
}

func (t *PatchTool) Name() string { return "Patch" }
func (t *PatchTool) Description() string {
	return "Apply line-anchored patches atomically with optional verification"
}
func (t *PatchTool) Icon() string { return IconPatch }

func (t *PatchTool) RequiresPermission() bool { return true }

func (t *PatchTool) PreparePermission(ctx context.Context, params map[string]any, cwd string) (*perm.PermissionRequest, error) {
	req, err := parsePatchRequest(params, cwd)
	if err != nil {
		return nil, err
	}
	_, staged, err := stagePatchRequest(req)
	if err != nil {
		return nil, &tool.ToolError{Message: err.Error()}
	}
	summary := summarizeStaged(staged)

	filePath := ""
	description := fmt.Sprintf("Patch %d files", len(staged.Files))
	if len(staged.Files) == 1 {
		filePath = staged.Files[0].Path
		description = "Patch file"
	}
	return &perm.PermissionRequest{
		ID:          tool.GenerateRequestID(),
		ToolName:    t.Name(),
		FilePath:    filePath,
		Description: description,
		DiffMeta:    summary.meta,
	}, nil
}

func (t *PatchTool) ExecuteApproved(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	start := time.Now()
	req, err := parsePatchRequest(params, cwd)
	if err != nil {
		return toolresult.NewErrorResult(t.Name(), err.Error())
	}
	_, staged, err := stagePatchRequest(req)
	if err != nil {
		return toolresult.NewErrorResult(t.Name(), err.Error())
	}
	if err := staged.Commit(func(path string, data []byte) error {
		return atomicfile.WriteFile(path, data, 0o644)
	}); err != nil {
		return toolresult.NewErrorResult(t.Name(), "failed to write patch: "+err.Error())
	}
	for _, f := range staged.Files {
		RecordFileWritten(f.Path, ctx)
	}

	summary := summarizeStaged(staged)
	output := patchOutputLine(staged)
	details := summary.details
	success := true
	errMsg := ""

	if req.verify != nil {
		changed := make([]string, len(staged.Files))
		for i, f := range staged.Files {
			changed[i] = f.Path
		}
		vres := verify.Run(ctx, cwd, changed, *req.verify)
		vdetails := toVerifyDetails(vres)
		details.Verify = vdetails
		output += "\n" + vres.Summary
		if !vres.OK {
			success = false
			errMsg = "patch applied, verification failed"
		}
	}

	hookFiles := make([]map[string]any, len(staged.Files))
	for i, f := range staged.Files {
		hookFiles[i] = map[string]any{
			"filePath":        f.Path,
			"hunks":           f.Hunks,
			"originalFile":    string(f.Original),
			"structuredPatch": []any{},
			"userModified":    false,
		}
	}
	hookResponse := map[string]any{
		"files":        hookFiles,
		"userModified": false,
	}

	subtitle := fmt.Sprintf("%d files", len(staged.Files))
	if len(staged.Files) == 1 {
		subtitle = staged.Files[0].Path
	}
	result := toolresult.ToolResult{
		Success:      success,
		Output:       output,
		Error:        errMsg,
		Details:      details,
		HookResponse: hookResponse,
		Metadata: toolresult.ResultMetadata{
			Title:     t.Name(),
			Icon:      t.Icon(),
			Subtitle:  subtitle,
			ItemCount: len(staged.Files),
			Duration:  time.Since(start),
		},
	}
	paths := make([]string, len(staged.Files))
	for i, f := range staged.Files {
		paths[i] = f.Path
	}
	return withAutoLSP(ctx, cwd, paths, result)
}

func (t *PatchTool) Execute(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	return t.ExecuteApproved(ctx, params, cwd)
}

func parsePatchRequest(params map[string]any, cwd string) (*patchRequest, error) {
	rawFiles, ok := params["files"].([]any)
	if !ok || len(rawFiles) == 0 {
		return nil, &tool.ToolError{Message: "files must be a non-empty array of {path, hunks} objects"}
	}

	timeout := defaultShellTimeoutMS * time.Millisecond
	if rawTimeout, exists := params["timeout_ms"]; exists && rawTimeout != nil {
		d, err := shellTimeoutValue(rawTimeout, "timeout_ms")
		if err != nil {
			return nil, &tool.ToolError{Message: err.Error()}
		}
		timeout = d
	}

	req := &patchRequest{}
	seen := make(map[string]bool, len(rawFiles))
	for i, item := range rawFiles {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d]: must be an object", i)}
		}
		rawPath, ok := entry["path"].(string)
		if !ok || rawPath == "" {
			return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d]: path must be a non-empty string", i)}
		}
		filePath := filepath.Clean(resolveEditPath(rawPath, cwd))
		if seen[filePath] {
			return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d]: duplicate path %s", i, filePath)}
		}
		seen[filePath] = true

		rawHunks, ok := entry["hunks"].([]any)
		if !ok || len(rawHunks) == 0 {
			return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks must be a non-empty array of {at, delete, insert} objects", i)}
		}
		hunks := make([]patch.Hunk, 0, len(rawHunks))
		for j, rawHunk := range rawHunks {
			hunkEntry, ok := rawHunk.(map[string]any)
			if !ok {
				return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks[%d]: must be an object", i, j)}
			}
			rawAt, ok := hunkEntry["at"].(string)
			if !ok || rawAt == "" {
				return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks[%d]: at must be a non-empty anchor string", i, j)}
			}
			at, err := patch.ParseAnchor(rawAt)
			if err != nil {
				return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks[%d]: %v", i, j, err)}
			}
			del := 0
			if rawDelete, exists := hunkEntry["delete"]; exists && rawDelete != nil {
				n, ok := parsePatchInt(rawDelete)
				if !ok || n < 0 {
					return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks[%d]: delete must be a non-negative integer", i, j)}
				}
				del = n
			}
			insert, err := parsePatchInsert(hunkEntry["insert"])
			if err != nil {
				return nil, &tool.ToolError{Message: fmt.Sprintf("files[%d].hunks[%d]: %v", i, j, err)}
			}
			hunks = append(hunks, patch.Hunk{At: at, Delete: del, Insert: insert})
		}
		req.files = append(req.files, patch.FilePatch{Path: filePath, Hunks: hunks})
	}

	if rawVerify, exists := params["verify"]; exists && rawVerify != nil {
		verifyEntry, ok := rawVerify.(map[string]any)
		if !ok {
			return nil, &tool.ToolError{Message: "verify must be an object with optional build and tests fields"}
		}
		plan := &verify.VerifyPlan{Timeout: timeout}
		if rawBuild, exists := verifyEntry["build"]; exists && rawBuild != nil {
			build, ok := rawBuild.(bool)
			if !ok {
				return nil, &tool.ToolError{Message: "verify.build must be a boolean"}
			}
			plan.Build = build
		}
		if rawTests, exists := verifyEntry["tests"]; exists {
			tests, err := verify.ParseTestsValue(rawTests)
			if err != nil {
				return nil, &tool.ToolError{Message: "verify." + err.Error()}
			}
			plan.Tests = tests
		}
		if !plan.Build && !plan.TestsEnabled() {
			return nil, &tool.ToolError{Message: "verify must enable build or tests"}
		}
		req.verify = plan
	}
	return req, nil
}

func parsePatchInt(v any) (int, bool) {
	var n float64
	switch value := v.(type) {
	case int:
		return value, true
	case int64:
		return int(value), int64(int(value)) == value
	case float64:
		n = value
	case json.Number:
		f, err := value.Float64()
		if err != nil {
			return 0, false
		}
		n = f
	default:
		return 0, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 || n > math.MaxInt32 {
		return 0, false
	}
	return int(n), true
}

func parsePatchInsert(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	switch items := raw.(type) {
	case []string:
		return append([]string(nil), items...), nil
	case []any:
		out := make([]string, 0, len(items))
		for k, item := range items {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("insert[%d] must be a string", k)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("insert must be an array of strings")
	}
}

func stagePatchRequest(req *patchRequest) (map[string][]byte, *patch.Staged, error) {
	contents := make(map[string][]byte, len(req.files))
	for _, fp := range req.files {
		data, err := os.ReadFile(fp.Path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil, fmt.Errorf("file not found: %s", fp.Path)
			}
			return nil, nil, fmt.Errorf("failed to read %s: %w", fp.Path, err)
		}
		contents[fp.Path] = data
	}
	staged, err := patch.Stage(contents, patch.Set{Files: req.files})
	if err != nil {
		return nil, nil, err
	}
	return contents, staged, nil
}

type stagedSummary struct {
	meta    *perm.DiffMetadata
	details toolresult.PatchDetails
}

func summarizeStaged(staged *patch.Staged) stagedSummary {
	details := toolresult.PatchDetails{
		Files: make([]toolresult.PatchFileDetails, 0, len(staged.Files)),
	}
	var combined *perm.DiffMetadata
	if len(staged.Files) > 1 {
		combined = &perm.DiffMetadata{}
	}
	var unified strings.Builder
	for _, f := range staged.Files {
		oldContent := string(f.Original)
		newContent := string(f.Content)
		changes := perm.GenerateDiff(f.Path, oldContent, newContent)
		storedDiff, truncatedLines := perm.CapUnifiedDiff(changes.UnifiedDiff, maxStoredDiffLines)
		details.Files = append(details.Files, toolresult.PatchFileDetails{
			Path:               f.Path,
			Hunks:              f.Hunks,
			AddedLines:         changes.AddedCount,
			RemovedLines:       changes.RemovedCount,
			UnifiedDiff:        storedDiff,
			TruncatedDiffLines: truncatedLines,
		})
		details.AddedLines += changes.AddedCount
		details.RemovedLines += changes.RemovedCount
		if combined != nil {
			unified.WriteString(changes.UnifiedDiff)
			combined.Lines = append(combined.Lines, changes.Lines...)
			combined.AddedCount += changes.AddedCount
			combined.RemovedCount += changes.RemovedCount
		} else {
			combined = changes
		}
	}
	if combined != nil && len(staged.Files) > 1 {
		combined.UnifiedDiff = unified.String()
	}
	return stagedSummary{meta: combined, details: details}
}

func patchOutputLine(staged *patch.Staged) string {
	if len(staged.Files) == 1 {
		f := staged.Files[0]
		return fmt.Sprintf("Patched %s (%d hunk(s), +%d -%d)", f.Path, f.Hunks, f.Stats.Added, f.Stats.Removed)
	}
	totalAdded, totalRemoved := 0, 0
	paths := make([]string, 0, len(staged.Files))
	for _, f := range staged.Files {
		totalAdded += f.Stats.Added
		totalRemoved += f.Stats.Removed
		paths = append(paths, f.Path)
	}
	listed := paths
	if len(listed) > 5 {
		listed = append(append([]string(nil), listed[:5]...), fmt.Sprintf("... (+%d more)", len(paths)-5))
	}
	return fmt.Sprintf("Patched %d files (+%d -%d): %s", len(staged.Files), totalAdded, totalRemoved, strings.Join(listed, ", "))
}

func toVerifyDetails(r verify.VerifyResult) *toolresult.VerifyDetails {
	ran := r.Format.Status != verify.StatusSkipped || r.Build.Status != verify.StatusSkipped || r.Tests.Status != verify.StatusSkipped
	details := &toolresult.VerifyDetails{
		Ran:        ran,
		OK:         r.OK,
		Summary:    r.Summary,
		Format:     toVerifyStepDetails(r.Format),
		Build:      toVerifyStepDetails(r.Build),
		Tests:      toVerifyStepDetails(r.Tests),
		DurationMS: r.Duration.Milliseconds(),
	}
	for _, d := range r.Diagnostics {
		detail := toolresult.VerifyDiagnosticDetail{
			Path:      d.Path,
			Line:      d.Line,
			Column:    d.Column,
			Message:   d.Message,
			Signature: d.Signature,
		}
		for _, c := range d.Context {
			detail.Context = append(detail.Context, toolresult.VerifyContextLine{Line: c.Line, Text: c.Text})
		}
		details.Diagnostics = append(details.Diagnostics, detail)
	}
	return details
}

func toVerifyStepDetails(step verify.StepResult) toolresult.VerifyStepDetails {
	return toolresult.VerifyStepDetails{
		Status:     string(step.Status),
		DurationMS: step.Duration.Milliseconds(),
		Output:     step.Output,
		Truncated:  step.Truncated,
	}
}

func init() {
	tool.Register(&PatchTool{})
}
