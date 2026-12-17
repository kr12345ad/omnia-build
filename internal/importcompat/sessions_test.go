package importcompat

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/session"
)

func createOpenCodeFixtureDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE session_v2 (id text PRIMARY KEY, title text, directory text, time_created integer NOT NULL, time_updated integer NOT NULL)`,
		`CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	return db
}

func insertOpenCodeSession(t *testing.T, db *sql.DB, id, title, directory string, createdMS, updatedMS int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO session_v2 (id, title, directory, time_created, time_updated) VALUES (?, ?, ?, ?, ?)`,
		id, title, directory, createdMS, updatedMS); err != nil {
		t.Fatal(err)
	}
}

func insertOpenCodeMessage(t *testing.T, db *sql.DB, id, sessionID, typ string, seq, ts int64, data string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, sessionID, typ, seq, ts, ts, data); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCodeSessionCurrentImportApplyAndIdempotency(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	t.Setenv("HOME", home)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	db := createOpenCodeFixtureDB(t, dbPath)
	const sessionID = "ses_current_test"
	otherDir := filepath.Join(home, "elsewhere")
	insertOpenCodeSession(t, db, sessionID, "Imported OpenCode Session", otherDir, 1_700_000_000_000, 1_700_000_010_000)
	insertOpenCodeMessage(t, db, "m1", sessionID, "user", 1, 1_700_000_001_000, `{"time":{"created":1700000001000},"text":"hello from opencode"}`)
	insertOpenCodeMessage(t, db, "m2", sessionID, "assistant", 2, 1_700_000_002_000, `{"time":{"created":1700000002000},"model":{"id":"model-a","providerID":"provider-a"},"content":[{"type":"reasoning","text":"ignored"},{"type":"text","text":"hi there"},{"type":"tool","name":"shell"}]}`)
	insertOpenCodeMessage(t, db, "m3", sessionID, "synthetic", 3, 1_700_000_003_000, `{"text":"background notice"}`)
	insertOpenCodeMessage(t, db, "m4", sessionID, "compaction", 4, 1_700_000_004_000, `{"time":{"created":1700000004000},"status":"completed","summary":"compacted context summary"}`)
	insertOpenCodeMessage(t, db, "m5", sessionID, "compaction", 5, 1_700_000_005_000, `{"status":"failed","summary":"failed summary"}`)
	insertOpenCodeMessage(t, db, "m6", sessionID, "user", 6, 1_700_000_006_000, `{"time":{"created":1700000006000},"text":"follow up"}`)
	insertOpenCodeMessage(t, db, "m7", sessionID, "assistant", 7, 1_700_000_007_000, `{"time":{"created":1700000007000},"model":{"id":"model-a","providerID":"provider-a"},"content":[{"type":"text","text":"final answer"}]}`)
	// A second recent session in the same project for project-scoped discovery.
	insertOpenCodeSession(t, db, "ses_project", "Project Session", project, 1_700_000_100_000, 1_700_000_200_000)
	insertOpenCodeMessage(t, db, "p1", "ses_project", "user", 1, 1_700_000_101_000, `{"text":"project prompt"}`)
	insertOpenCodeMessage(t, db, "p2", "ses_project", "assistant", 2, 1_700_000_102_000, `{"model":{"id":"model-b","providerID":"provider-b"},"content":[{"type":"text","text":"project answer"}]}`)

	getenv := func(name string) string {
		if name == "OPENCODE_SESSION_ID" {
			return sessionID
		}
		return ""
	}
	opts := Options{Source: SourceOpenCode, WorkDir: project, HomeDir: home, Getenv: getenv, Sessions: true, Current: true}
	plan, err := PlanImport(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sessions) != 1 {
		t.Fatalf("planned sessions = %d, want 1; warnings=%v", len(plan.Sessions), plan.Warnings)
	}
	sess := plan.Sessions[0]
	if sess.SourceID != sessionID || sess.Title != "Imported OpenCode Session" || sess.MessageCount() != 4 {
		t.Fatalf("planned session = %+v (messages=%d)", sess, sess.MessageCount())
	}
	var sawCompaction bool
	for _, item := range sess.Items {
		if item.Kind == sessionItemCompaction {
			sawCompaction = true
			if item.Text != "compacted context summary" {
				t.Fatalf("compaction summary = %q", item.Text)
			}
		}
	}
	if !sawCompaction {
		t.Fatal("completed compaction was not planned")
	}
	if !strings.Contains(plan.Summary(), "1 session(s)") {
		t.Fatalf("summary = %q", plan.Summary())
	}
	// Planning alone must not create a San session store.
	if _, err := os.Stat(filepath.Join(home, ".san", "projects")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created project session store: %v", err)
	}

	result, err := plan.ApplySessions(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || result.Skipped != 0 || len(result.IDs) != 1 {
		t.Fatalf("apply result = %+v", result)
	}
	store, err := session.OpenStore(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	listed, err := store.List(context.Background(), session.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("listed sessions = %d, want 1", len(listed.Items))
	}
	if listed.Items[0].Overview.Messages < 4 {
		t.Fatalf("imported overview = %+v", listed.Items[0])
	}
	projection, err := store.Read(context.Background(), result.IDs[0])
	if err != nil {
		t.Fatal(err)
	}
	var allTexts []string
	for _, msg := range projection.AllMessages() {
		allTexts = append(allTexts, msg.Text())
	}
	joined := strings.Join(allTexts, "\n")
	if !strings.Contains(joined, "hello from opencode") || !strings.Contains(joined, "hi there") || !strings.Contains(joined, "follow up") || !strings.Contains(joined, "final answer") {
		t.Fatalf("imported messages missing text: %q", joined)
	}
	if strings.Contains(joined, "background notice") || strings.Contains(joined, "failed summary") {
		t.Fatalf("skipped source items leaked into import: %q", joined)
	}
	if !strings.Contains(joined, "compacted context summary") {
		t.Fatalf("compaction summary missing from imported session: %q", joined)
	}
	var sawCompactEvent bool
	for _, ev := range projection.Events() {
		if _, ok := ev.Payload.(*session.ContextCompactPayload); ok {
			sawCompactEvent = true
		}
	}
	if !sawCompactEvent {
		t.Fatal("imported session has no context.compact event")
	}

	// Re-importing the same session is a no-op.
	again, err := PlanImport(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Sessions) != 1 {
		t.Fatalf("re-plan sessions = %d", len(again.Sessions))
	}
	secondResult, err := again.ApplySessions(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if secondResult.Imported != 0 || secondResult.Skipped != 1 {
		t.Fatalf("second apply = %+v", secondResult)
	}
	if again.Counts[kindSession] != 0 {
		t.Fatalf("skipped session still counted: %v", again.Counts)
	}
	if !strings.Contains(again.Summary(), "already imported") {
		t.Fatalf("missing skip warning: %s", again.Summary())
	}

	// Recent project-session selection picks the session whose directory
	// matches the current project and supports an explicit limit.
	recent, err := PlanImport(Options{Source: SourceOpenCode, WorkDir: project, HomeDir: home, Sessions: true, SessionLimit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent.Sessions) != 1 || recent.Sessions[0].SourceID != "ses_project" {
		t.Fatalf("recent sessions = %+v", recent.Sessions)
	}
	explicit, err := PlanImport(Options{Source: SourceOpenCode, WorkDir: project, HomeDir: home, Sessions: true, SessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	if len(explicit.Sessions) != 1 || explicit.Sessions[0].SourceID != sessionID {
		t.Fatalf("explicit session lookup = %+v", explicit.Sessions)
	}
}

func TestOpenCodeSessionImportReadsSessionPartText(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	t.Setenv("HOME", home)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	db := createOpenCodeFixtureDB(t, dbPath)
	if _, err := db.Exec(`CREATE TABLE session_part (
		message_id text NOT NULL, session_id text NOT NULL, ordinal integer NOT NULL,
		type text NOT NULL, call_id text, time_created integer NOT NULL,
		time_updated integer NOT NULL, data text NOT NULL,
		PRIMARY KEY (message_id, ordinal))`); err != nil {
		t.Fatalf("session_part schema: %v", err)
	}
	const sessionID = "ses_parts_test"
	insertOpenCodeSession(t, db, sessionID, "Parts Session", project, 1_700_000_000_000, 1_700_000_010_000)
	insertOpenCodeMessage(t, db, "m1", sessionID, "user", 1, 1_700_000_001_000, `{"time":{"created":1700000001000},"text":"question with parts"}`)
	insertOpenCodeMessage(t, db, "m2", sessionID, "assistant", 2, 1_700_000_002_000, `{"time":{"created":1700000002000},"model":{"id":"model-a","providerID":"provider-a"},"content":[]}`)
	insertOpenCodeMessage(t, db, "m3", sessionID, "assistant", 3, 1_700_000_003_000, `{"time":{"created":1700000003000},"model":{"id":"model-a","providerID":"provider-a"},"content":[]}`)
	insertOpenCodeMessage(t, db, "m4", sessionID, "assistant", 4, 1_700_000_004_000, `{"time":{"created":1700000004000},"model":{"id":"model-a","providerID":"provider-a"},"content":[]}`)
	for _, part := range []struct {
		id      string
		ordinal int
		typ     string
		data    string
	}{
		{"m2", 1, "reasoning", `{"type":"reasoning","text":"private reasoning"}`},
		{"m2", 2, "text", `{"type":"text","text":"first part of the answer"}`},
		{"m2", 3, "tool", `{"type":"tool","name":"shell"}`},
		{"m2", 4, "text", `{"type":"text","text":"second part of the answer"}`},
		{"m3", 1, "text", `{"type":"text","text":"follow-up answer"}`},
	} {
		if _, err := db.Exec(`INSERT INTO session_part (message_id, session_id, ordinal, type, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			part.id, sessionID, part.ordinal, part.typ, 1_700_000_002_000, 1_700_000_002_000, part.data); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{Source: SourceOpenCode, WorkDir: project, HomeDir: home, Sessions: true, SessionID: sessionID}
	plan, err := PlanImport(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sessions) != 1 {
		t.Fatalf("planned sessions = %d, warnings=%v", len(plan.Sessions), plan.Warnings)
	}
	sess := plan.Sessions[0]
	if sess.MessageCount() != 3 {
		t.Fatalf("messages = %d, want 3: %+v", sess.MessageCount(), sess.Items)
	}
	var texts []string
	for _, item := range sess.Items {
		texts = append(texts, item.Text)
	}
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"question with parts", "first part of the answer", "second part of the answer", "follow-up answer"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %q", want, joined)
		}
	}
	if strings.Contains(joined, "private reasoning") {
		t.Fatalf("reasoning part leaked into import: %q", joined)
	}
}

func TestClaudeSessionImportAndProjectFilter(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	other := realTempDir(t)
	t.Setenv("HOME", home)
	writeClaudeTranscript(t, home, "proj-a", "claude-session-1", "Claude Session Title", project, true)
	writeClaudeTranscript(t, home, "proj-b", "claude-other", "Other Session", other, false)

	plan, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home, Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sessions) != 1 {
		t.Fatalf("planned Claude sessions = %d, want 1; warnings=%v", len(plan.Sessions), plan.Warnings)
	}
	sess := plan.Sessions[0]
	if sess.SourceID != "claude-session-1" || sess.Title != "Claude Session Title" || sess.MessageCount() != 3 {
		t.Fatalf("claude session = %+v (messages=%d)", sess, sess.MessageCount())
	}
	if sess.Directory != project {
		t.Fatalf("claude directory = %q, want %q", sess.Directory, project)
	}
	result, err := plan.ApplySessions(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 {
		t.Fatalf("apply result = %+v", result)
	}
	store, err := session.OpenStore(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	projection, err := store.Read(context.Background(), result.IDs[0])
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, msg := range projection.AllMessages() {
		texts = append(texts, msg.Text())
	}
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"Hello Claude", "Hello from Claude", "follow-up question"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("imported Claude session missing %q: %q", want, joined)
		}
	}
	if strings.Contains(joined, "sidechain secret") || strings.Contains(joined, "tool result noise") {
		t.Fatalf("skipped Claude lines leaked: %q", joined)
	}

	explicit, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home, Sessions: true, SessionID: "claude-session-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(explicit.Sessions) != 1 || explicit.Sessions[0].SourceID != "claude-session-1" {
		t.Fatalf("explicit Claude session lookup = %+v", explicit.Sessions)
	}
}

func writeClaudeTranscript(t *testing.T, home, projectDir, id, summary, cwd string, sidechain bool) {
	t.Helper()
	path := filepath.Join(home, ".claude", "projects", projectDir, id+".jsonl")
	lines := []string{
		`{"type":"summary","summary":` + quoteTestJSON(summary) + `,"sessionId":` + quoteTestJSON(id) + `}`,
		`{"type":"user","sessionId":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"uuid":"u1","timestamp":"2026-12-15T10:00:00.000Z","message":{"role":"user","content":"Hello Claude"}}`,
		`{"type":"assistant","sessionId":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"uuid":"a1","timestamp":"2026-12-15T10:00:01.000Z","message":{"role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"Hello from Claude"},{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"user","sessionId":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"uuid":"u-tool","timestamp":"2026-12-15T10:00:02.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"tool result noise"}]}}`,
		`{"type":"assistant","sessionId":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"uuid":"a-side","isSidechain":` + boolLiteral(sidechain) + `,"timestamp":"2026-12-15T10:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"sidechain secret"}]}}`,
		`{"type":"user","sessionId":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"uuid":"u2","timestamp":"2026-12-15T10:00:04.000Z","message":{"role":"user","content":[{"type":"text","text":"follow-up question"}]}}`,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func boolLiteral(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func quoteTestJSON(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func writeCodexTranscript(t *testing.T, home, relPath, id, cwd string) string {
	t.Helper()
	path := filepath.Join(home, ".codex", "sessions", relPath)
	lines := []string{
		`{"timestamp":"2026-12-15T09:00:00.000Z","type":"session_meta","payload":{"id":` + quoteTestJSON(id) + `,"cwd":` + quoteTestJSON(cwd) + `,"timestamp":"2026-12-15T09:00:00.000Z"}}`,
		`{"timestamp":"2026-12-15T09:00:01.000Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"developer instructions ignored"}]}}`,
		`{"timestamp":"2026-12-15T09:00:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context><cwd>/tmp</cwd></environment_context>"}]}}`,
		`{"timestamp":"2026-12-15T09:00:03.000Z","type":"response_item","payload":{"type":"message","id":"cu1","role":"user","content":[{"type":"input_text","text":"hi codex"}]}}`,
		`{"timestamp":"2026-12-15T09:00:04.000Z","type":"response_item","payload":{"type":"message","id":"ca1","role":"assistant","content":[{"type":"output_text","text":"hi from codex"}]}}`,
		`{"timestamp":"2026-12-15T09:00:05.000Z","type":"response_item","payload":{"type":"function_call","name":"exec_command"}}`,
		`{"timestamp":"2026-12-15T09:00:06.000Z","type":"response_item","payload":{"type":"message","id":"cu2","role":"user","content":[{"type":"input_text","text":"second question"}]}}`,
		`{"timestamp":"2026-12-15T09:00:07.000Z","type":"response_item","payload":{"type":"message","id":"ca2","role":"assistant","content":[{"type":"output_text","text":"second answer"}]}}`,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodexSessionImportAndSelection(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	other := realTempDir(t)
	t.Setenv("HOME", home)
	writeCodexTranscript(t, home, filepath.Join("2026", "12", "15", "rollout-2026-12-15T09-00-00-thread-main.jsonl"), "thread-main", project)
	writeCodexTranscript(t, home, filepath.Join("2026", "12", "14", "rollout-2026-12-14T09-00-00-thread-other.jsonl"), "thread-other", other)
	// A tiny continuation rollout for the main thread with no user/assistant text.
	writeTestFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "15", "rollout-2026-12-15T10-00-00-thread-cont.jsonl"),
		`{"timestamp":"2026-12-15T10:00:00.000Z","type":"session_meta","payload":{"id":"thread-cont","session_id":"thread-main","parent_thread_id":"thread-main","cwd":`+quoteTestJSON(project)+`}}`+"\n", 0o644)

	plan, err := PlanImport(Options{Source: SourceCodex, WorkDir: project, HomeDir: home, Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sessions) != 1 {
		t.Fatalf("planned Codex sessions = %d, want 1; warnings=%v", len(plan.Sessions), plan.Warnings)
	}
	sess := plan.Sessions[0]
	if sess.SourceID != "thread-main" || sess.MessageCount() != 4 || sess.Title != "hi codex" {
		t.Fatalf("codex session = %+v (messages=%d)", sess, sess.MessageCount())
	}
	result, err := plan.ApplySessions(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 {
		t.Fatalf("apply result = %+v", result)
	}
	store, err := session.OpenStore(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	projection, err := store.Read(context.Background(), result.IDs[0])
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, msg := range projection.AllMessages() {
		texts = append(texts, msg.Text())
	}
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"hi codex", "hi from codex", "second question", "second answer"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("imported Codex session missing %q: %q", want, joined)
		}
	}
	if strings.Contains(joined, "developer instructions ignored") || strings.Contains(joined, "environment_context") {
		t.Fatalf("Codex context noise leaked: %q", joined)
	}

	// Explicit ID and current-session env selection resolve the same rollout.
	explicit, err := PlanImport(Options{Source: SourceCodex, WorkDir: project, HomeDir: home, Sessions: true, SessionID: "thread-main"})
	if err != nil {
		t.Fatal(err)
	}
	if len(explicit.Sessions) != 1 || explicit.Sessions[0].SourceID != "thread-main" {
		t.Fatalf("explicit codex lookup = %+v", explicit.Sessions)
	}
	current, err := PlanImport(Options{Source: SourceCodex, WorkDir: project, HomeDir: home, Sessions: true, Current: true, Getenv: func(name string) string {
		if name == "CODEX_THREAD_ID" {
			return "thread-other"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Sessions) != 1 || current.Sessions[0].SourceID != "thread-other" {
		t.Fatalf("current codex lookup = %+v", current.Sessions)
	}
}

func TestParseArgsSessionFlags(t *testing.T) {
	req, err := ParseArgs([]string{"opencode", "--sessions", "--current", "--limit", "7"})
	if err != nil {
		t.Fatal(err)
	}
	if !req.Options.Sessions || !req.Options.Current || req.Options.SessionLimit != 7 {
		t.Fatalf("parsed session flags = %+v", req.Options)
	}
	req, err = ParseArgs([]string{"--session=ses_abc", "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if !req.Options.Sessions || req.Options.SessionID != "ses_abc" {
		t.Fatalf("parsed explicit session = %+v", req.Options)
	}
	if _, err := ParseArgs([]string{"--session", "a", "--current"}); err == nil {
		t.Fatal("--session with --current accepted")
	}
	for _, bad := range [][]string{{"--session"}, {"--limit"}, {"--limit", "0"}, {"--limit", "abc"}, {"--limit", "1001"}} {
		if _, err := ParseArgs(bad); err == nil {
			t.Fatalf("ParseArgs(%v) succeeded, want error", bad)
		}
	}
}

func TestSessionDirectoryMatchesProject(t *testing.T) {
	root := realTempDir(t)
	sub := filepath.Join(root, "internal", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := realTempDir(t)
	if !sessionDirectoryMatches(root, sub, root) || !sessionDirectoryMatches(sub, sub, root) {
		t.Fatal("session under project did not match")
	}
	if sessionDirectoryMatches(outside, sub, root) {
		t.Fatal("session outside project matched")
	}
	if sessionDirectoryMatches("", sub, root) {
		t.Fatal("empty session directory matched")
	}
}
