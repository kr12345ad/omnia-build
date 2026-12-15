package toolresult

// PatchDetails is the structured summary of an applied Patch call, including
// optional verification results. Fixed JSON-friendly fields keep it compact
// and cache-friendly for the TUI and session records.
type PatchDetails struct {
	Files        []PatchFileDetails `json:"files"`
	AddedLines   int                `json:"addedLines"`
	RemovedLines int                `json:"removedLines"`
	Verify       *VerifyDetails     `json:"verify,omitempty"`
}

// PatchFileDetails describes one staged file in a Patch call.
type PatchFileDetails struct {
	Path               string `json:"path"`
	Hunks              int    `json:"hunks"`
	AddedLines         int    `json:"addedLines"`
	RemovedLines       int    `json:"removedLines"`
	UnifiedDiff        string `json:"unifiedDiff,omitempty"`
	TruncatedDiffLines int    `json:"truncatedDiffLines,omitempty"`
}

// VerifyDetails is the structured verification outcome attached to a Patch
// result. Durations are milliseconds and outputs are already bounded.
type VerifyDetails struct {
	Ran         bool                     `json:"ran"`
	OK          bool                     `json:"ok"`
	Summary     string                   `json:"summary,omitempty"`
	Format      VerifyStepDetails        `json:"format"`
	Build       VerifyStepDetails        `json:"build"`
	Tests       VerifyStepDetails        `json:"tests"`
	Diagnostics []VerifyDiagnosticDetail `json:"diagnostics,omitempty"`
	DurationMS  int64                    `json:"durationMs"`
}

// VerifyStepDetails is one verification step's bounded status.
type VerifyStepDetails struct {
	Status     string `json:"status"`
	DurationMS int64  `json:"durationMs"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// VerifyDiagnosticDetail carries a compiler/gofmt diagnostic with optional
// source context for display.
type VerifyDiagnosticDetail struct {
	Path      string              `json:"path,omitempty"`
	Line      int                 `json:"line,omitempty"`
	Column    int                 `json:"column,omitempty"`
	Message   string              `json:"message"`
	Signature string              `json:"signature,omitempty"`
	Context   []VerifyContextLine `json:"context,omitempty"`
}

// VerifyContextLine is one source line attached to a diagnostic.
type VerifyContextLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}
