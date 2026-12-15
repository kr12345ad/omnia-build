package fs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/patch"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
)

func readAnchors(t *testing.T, filePath string, extra map[string]any) toolresult.ToolResult {
	t.Helper()
	params := map[string]any{"file_path": filePath, "anchors": true}
	for k, v := range extra {
		params[k] = v
	}
	res := (&ReadTool{}).Execute(context.Background(), params, "")
	if !res.Success {
		t.Fatalf("Read anchors failed: %s", res.FormatForLLM())
	}
	return res
}

func anchorAt(t *testing.T, res toolresult.ToolResult, lineNo int) string {
	t.Helper()
	for _, l := range res.Lines {
		if l.LineNo == lineNo {
			prefix, _, ok := strings.Cut(l.Text, "|")
			if !ok {
				t.Fatalf("anchored line %d has no prefix: %q", lineNo, l.Text)
			}
			if _, err := patch.ParseAnchor(prefix); err != nil {
				t.Fatalf("anchored line %d prefix %q: %v", lineNo, prefix, err)
			}
			return prefix
		}
	}
	t.Fatalf("line %d not found in Read result", lineNo)
	return ""
}

func TestReadAnchorsOptInAndDefaultUnchanged(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	def := (&ReadTool{}).Execute(context.Background(), map[string]any{"file_path": filePath}, dir)
	if !def.Success {
		t.Fatal(def.FormatForLLM())
	}
	const wantDefault = "     1\talpha\n     2\tbeta\n     3\tgamma\n"
	if got := def.FormatForLLM(); got != wantDefault {
		t.Fatalf("default Read output = %q, want %q", got, wantDefault)
	}
	if def.Lines[0].Text != "alpha" || def.Lines[0].Type != toolresult.LineNormal {
		t.Fatalf("default line = %+v", def.Lines[0])
	}
	// Explicit anchors=false is byte-identical to the default.
	off := (&ReadTool{}).Execute(context.Background(), map[string]any{"file_path": filePath, "anchors": false}, dir)
	if got := off.FormatForLLM(); got != def.FormatForLLM() {
		t.Fatalf("anchors=false output = %q, want %q", got, def.FormatForLLM())
	}

	on := readAnchors(t, filePath, nil)
	wantOn := fmt.Sprintf("1:%s|alpha\n2:%s|beta\n3:%s|gamma\n",
		patch.FormatHash(patch.HashLine("alpha")),
		patch.FormatHash(patch.HashLine("beta")),
		patch.FormatHash(patch.HashLine("gamma")),
	)
	if got := on.FormatForLLM(); got != wantOn {
		t.Fatalf("anchors=true output = %q, want %q", got, wantOn)
	}
	if on.Lines[0].Type != toolresult.LineAnchored || on.Lines[1].Text != fmt.Sprintf("2:%s|beta", patch.FormatHash(patch.HashLine("beta"))) {
		t.Fatalf("anchored lines = %+v", on.Lines[:2])
	}
	// Hook payload keeps the raw file text without anchor prefixes.
	hook := on.HookResponse.(map[string]any)
	fileHook := hook["file"].(map[string]any)
	if got := fileHook["content"].(string); got != "alpha\nbeta\ngamma\n" {
		t.Fatalf("hook content = %q", got)
	}

	// Offset/limit keep true file line numbers in anchor prefixes.
	page := readAnchors(t, filePath, map[string]any{"offset": 2, "limit": 2})
	wantPage := fmt.Sprintf("2:%s|beta\n3:%s|gamma\n",
		patch.FormatHash(patch.HashLine("beta")),
		patch.FormatHash(patch.HashLine("gamma")),
	)
	if got := page.FormatForLLM(); got != wantPage {
		t.Fatalf("paged anchors output = %q, want %q", got, wantPage)
	}
}

func TestReadAnchorsSchemaAndRegistration(t *testing.T) {
	readSchema := (&ReadTool{}).Schema()
	props := readSchema.Definition.(map[string]any)["properties"].(map[string]any)
	anchors, ok := props["anchors"].(map[string]any)
	if !ok || anchors["type"] != "boolean" {
		t.Fatalf("Read schema anchors property = %#v", props["anchors"])
	}

	resolved, ok := tool.Get("Patch")
	if !ok {
		t.Fatal("Patch tool not registered")
	}
	pt, ok := resolved.(*PatchTool)
	if !ok {
		t.Fatalf("Patch tool type = %T", resolved)
	}
	if !pt.RequiresPermission() {
		t.Fatal("Patch must require permission")
	}
	schema := pt.Schema()
	if schema.Name != "Patch" {
		t.Fatalf("schema name = %q", schema.Name)
	}
	def := schema.Definition.(map[string]any)
	topProps := def["properties"].(map[string]any)
	for _, key := range []string{"files", "verify", "timeout_ms"} {
		if _, exists := topProps[key]; !exists {
			t.Errorf("Patch schema missing %q", key)
		}
	}
	fileProps := topProps["files"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	hunkProps := fileProps["hunks"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"at", "delete", "insert"} {
		if _, exists := hunkProps[key]; !exists {
			t.Errorf("Patch hunk schema missing %q", key)
		}
	}
	verifyProps := topProps["verify"].(map[string]any)["properties"].(map[string]any)
	if _, exists := verifyProps["build"]; !exists {
		t.Error("Patch verify schema missing build")
	}
	if _, exists := verifyProps["tests"]; !exists {
		t.Error("Patch verify schema missing tests")
	}
}

func TestPatchReadAnchorsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(filePath, []byte("one\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := readAnchors(t, filePath, nil)
	at1 := anchorAt(t, read, 1)
	at3 := anchorAt(t, read, 3)

	params := map[string]any{
		"files": []any{
			map[string]any{
				"path": "doc.txt",
				"hunks": []any{
					map[string]any{"at": at3, "delete": 1, "insert": []any{"THREE", "three-and-half"}},
					map[string]any{"at": at1, "delete": 0, "insert": []any{"zero"}},
				},
			},
		},
	}
	pt := &PatchTool{}
	prep, err := pt.PreparePermission(context.Background(), params, dir)
	if err != nil {
		t.Fatalf("PreparePermission: %v", err)
	}
	if prep.ToolName != "Patch" || prep.FilePath != filePath || prep.Description != "Patch file" {
		t.Fatalf("permission request = %+v", prep)
	}
	if prep.DiffMeta == nil || prep.DiffMeta.AddedCount != 3 || prep.DiffMeta.RemovedCount != 1 {
		t.Fatalf("diff meta = %+v", prep.DiffMeta)
	}
	if prep.DiffMeta.UnifiedDiff == "" || len(prep.DiffMeta.Lines) == 0 {
		t.Fatal("permission diff missing unified diff lines")
	}

	result := pt.ExecuteApproved(context.Background(), params, dir)
	if !result.Success {
		t.Fatalf("ExecuteApproved failed: %s", result.Error)
	}
	if !strings.Contains(result.Output, "Patched "+filePath) || !strings.Contains(result.Output, "+3 -1") {
		t.Fatalf("output = %q", result.Output)
	}
	got, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	want := "zero\none\ntwo\nTHREE\nthree-and-half\nfour\n"
	if string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	details, ok := result.Details.(toolresult.PatchDetails)
	if !ok {
		t.Fatalf("details type = %T", result.Details)
	}
	if len(details.Files) != 1 || details.Files[0].Path != filePath || details.AddedLines != 3 || details.RemovedLines != 1 || details.Files[0].Hunks != 2 {
		t.Fatalf("details = %+v", details)
	}
	if details.Files[0].UnifiedDiff == "" || details.Verify != nil {
		t.Fatalf("details diff/verify = %+v", details)
	}
	if result.Metadata.Title != "Patch" || result.Metadata.Icon != IconPatch {
		t.Fatalf("metadata = %+v", result.Metadata)
	}
}

func TestPatchStaleAnchorRejectedWithFileUntouched(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "stale.txt")
	if err := os.WriteFile(filePath, []byte("alpha\nbravo\ncharlie\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := readAnchors(t, filePath, nil)
	stale := anchorAt(t, read, 2)
	// Change the file on disk after Read so the anchor no longer matches.
	if err := os.WriteFile(filePath, []byte("alpha\nBRAVO\ncharlie\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{
		"files": []any{
			map[string]any{
				"path":  filePath,
				"hunks": []any{map[string]any{"at": stale, "delete": 1, "insert": []any{"B"}}},
			},
		},
	}
	pt := &PatchTool{}
	if _, err := pt.PreparePermission(context.Background(), params, dir); err == nil || !strings.Contains(err.Error(), "stale anchor") {
		t.Fatalf("PreparePermission stale error = %v", err)
	}
	res := pt.ExecuteApproved(context.Background(), params, dir)
	if res.Success || !strings.Contains(res.Error, "stale anchor") || !strings.Contains(res.Error, "line 2") {
		t.Fatalf("ExecuteApproved stale result = %+v", res)
	}
	if !strings.Contains(res.Error, patch.FormatHash(patch.HashLine("BRAVO"))) {
		t.Fatalf("stale error missing actual hash: %q", res.Error)
	}
	if body, _ := os.ReadFile(filePath); string(body) != "alpha\nBRAVO\ncharlie\n" {
		t.Fatalf("file changed despite stale anchor: %q", body)
	}
}

func TestPatchMultiFileAtomicAndPermission(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(a, []byte("a1\na2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("b1\nb2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readA := readAnchors(t, a, nil)
	readB := readAnchors(t, b, nil)
	atA := anchorAt(t, readA, 1)
	atB := anchorAt(t, readB, 2)

	makeParams := func(bAnchor string) map[string]any {
		return map[string]any{
			"files": []any{
				map[string]any{"path": a, "hunks": []any{map[string]any{"at": atA, "delete": 1, "insert": []any{"A1"}}}},
				map[string]any{"path": b, "hunks": []any{map[string]any{"at": bAnchor, "delete": 1, "insert": []any{"B2"}}}},
			},
		}
	}
	pt := &PatchTool{}
	bad := makeParams("2:" + patch.FormatHash(patch.HashLine("wrong")))
	if res := pt.ExecuteApproved(context.Background(), bad, dir); res.Success {
		t.Fatal("multi-file patch with stale second file succeeded")
	}
	if body, _ := os.ReadFile(a); string(body) != "a1\na2\n" {
		t.Fatalf("a.txt changed before second-file failure: %q", body)
	}
	if body, _ := os.ReadFile(b); string(body) != "b1\nb2\n" {
		t.Fatalf("b.txt changed on failed patch: %q", body)
	}

	good := makeParams(atB)
	prep, err := pt.PreparePermission(context.Background(), good, dir)
	if err != nil {
		t.Fatalf("PreparePermission: %v", err)
	}
	if prep.FilePath != "" || prep.Description != "Patch 2 files" {
		t.Fatalf("multi permission = %+v", prep)
	}
	if prep.DiffMeta == nil || prep.DiffMeta.AddedCount != 2 || prep.DiffMeta.RemovedCount != 2 || len(prep.DiffMeta.Lines) == 0 {
		t.Fatalf("multi diff meta = %+v", prep.DiffMeta)
	}
	res := pt.ExecuteApproved(context.Background(), good, dir)
	if !res.Success {
		t.Fatalf("multi-file patch failed: %s", res.Error)
	}
	if !strings.Contains(res.Output, "Patched 2 files") || !strings.Contains(res.Output, "+2 -2") {
		t.Fatalf("output = %q", res.Output)
	}
	details := res.Details.(toolresult.PatchDetails)
	if len(details.Files) != 2 || details.AddedLines != 2 || details.RemovedLines != 2 {
		t.Fatalf("details = %+v", details)
	}
	if body, _ := os.ReadFile(a); string(body) != "A1\na2\n" {
		t.Fatalf("a.txt = %q", body)
	}
	if body, _ := os.ReadFile(b); string(body) != "b1\nB2\n" {
		t.Fatalf("b.txt = %q", body)
	}
}

func TestPatchPreservesCRLFAndNoFinalNewline(t *testing.T) {
	dir := t.TempDir()
	crlf := filepath.Join(dir, "win.txt")
	if err := os.WriteFile(crlf, []byte("one\r\ntwo\r\nthree\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := readAnchors(t, crlf, nil)
	at := anchorAt(t, read, 2)
	params := map[string]any{
		"files": []any{map[string]any{"path": "win.txt", "hunks": []any{map[string]any{"at": at, "delete": 1, "insert": []any{"TWO"}}}}},
	}
	res := (&PatchTool{}).ExecuteApproved(context.Background(), params, dir)
	if !res.Success {
		t.Fatalf("CRLF patch failed: %s", res.Error)
	}
	if body, _ := os.ReadFile(crlf); string(body) != "one\r\nTWO\r\nthree\r\n" {
		t.Fatalf("CRLF body = %q", body)
	}

	noNL := filepath.Join(dir, "nonl.txt")
	if err := os.WriteFile(noNL, []byte("a\nb"), 0o644); err != nil {
		t.Fatal(err)
	}
	readNoNL := readAnchors(t, noNL, nil)
	atB := anchorAt(t, readNoNL, 2)
	params = map[string]any{
		"files": []any{map[string]any{"path": noNL, "hunks": []any{map[string]any{"at": atB, "delete": 1, "insert": []any{"b", "c"}}}}},
	}
	res = (&PatchTool{}).ExecuteApproved(context.Background(), params, dir)
	if !res.Success {
		t.Fatalf("no-newline patch failed: %s", res.Error)
	}
	if body, _ := os.ReadFile(noNL); string(body) != "a\nb\nc" {
		t.Fatalf("no final newline body = %q", body)
	}
}

func TestPatchValidationErrors(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "v.txt")
	if err := os.WriteFile(filePath, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := readAnchors(t, filePath, nil)
	at := anchorAt(t, read, 1)
	fileWith := func(hunks []any) map[string]any {
		return map[string]any{"path": filePath, "hunks": hunks}
	}
	hunk := func(at any, del any, insert any) map[string]any {
		m := map[string]any{"at": at, "delete": del}
		if insert != nil {
			m["insert"] = insert
		}
		return m
	}
	validParams := func() map[string]any {
		return map[string]any{"files": []any{fileWith([]any{hunk(at, 1, []any{"y"})})}}
	}
	withVerify := func(verify any) map[string]any {
		p := validParams()
		p["verify"] = verify
		return p
	}
	withTimeout := func(ms any) map[string]any {
		p := validParams()
		p["timeout_ms"] = ms
		return p
	}
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"missing files", map[string]any{}, "files must be a non-empty array"},
		{"empty hunks", map[string]any{"files": []any{fileWith([]any{})}}, "hunks must be a non-empty array"},
		{"bad anchor", map[string]any{"files": []any{fileWith([]any{hunk("nope", 1, nil)})}}, "invalid anchor"},
		{"negative delete", map[string]any{"files": []any{fileWith([]any{hunk(at, -1, nil)})}}, "delete must be a non-negative integer"},
		{"bad insert", map[string]any{"files": []any{fileWith([]any{hunk(at, 1, []any{3})})}}, "insert[0] must be a string"},
		{"empty verify", withVerify(map[string]any{}), "verify must enable build or tests"},
		{"bad tests", withVerify(map[string]any{"tests": 3}), "tests must be a boolean"},
		{"bad verify build", withVerify(map[string]any{"build": "yes"}), "verify.build must be a boolean"},
		{"bad timeout", withTimeout(0), "timeout_ms must be a positive integer"},
		{"timeout too large", withTimeout(maxShellTimeoutMS + 1), "must not exceed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := (&PatchTool{}).ExecuteApproved(context.Background(), tc.params, dir)
			if res.Success || !strings.Contains(res.Error, tc.want) {
				t.Fatalf("result = %+v, want error containing %q", res, tc.want)
			}
		})
	}
}

func TestPatchVerifyInToolResult(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/ptest\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.go")
	mainSrc := `package main

func value() int {
	return 1
}

func main() {
	_ = value()
}
`
	testPath := filepath.Join(dir, "main_test.go")
	testSrc := `package main

import "testing"

func TestValue(t *testing.T) {
	if value() != 2 {
		t.Fatal("value != 2")
	}
}
`
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testPath, []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	read := readAnchors(t, mainPath, nil)
	returnAnchor := anchorAt(t, read, 4)
	pt := &PatchTool{}
	params := map[string]any{
		"files": []any{
			map[string]any{
				"path":  "main.go",
				"hunks": []any{map[string]any{"at": returnAnchor, "delete": 1, "insert": []any{"\treturn 2"}}},
			},
		},
		"verify": map[string]any{"build": true, "tests": true},
	}
	res := pt.ExecuteApproved(context.Background(), params, dir)
	if !res.Success {
		t.Fatalf("verified patch failed: %s\n%s", res.Error, res.Output)
	}
	if !strings.Contains(res.Output, "verify passed") || !strings.Contains(res.Output, "tests passed") {
		t.Fatalf("output = %q", res.Output)
	}
	details, ok := res.Details.(toolresult.PatchDetails)
	if !ok || details.Verify == nil {
		t.Fatalf("details = %+v", res.Details)
	}
	v := details.Verify
	if !v.Ran || !v.OK || v.Format.Status != "passed" || v.Build.Status != "passed" || v.Tests.Status != "passed" || v.Summary == "" {
		t.Fatalf("verify details = %+v", v)
	}

	// Introduce a compile error and verify it reports bounded diagnostics with
	// context in the same tool result.
	read = readAnchors(t, mainPath, nil)
	returnAnchor = anchorAt(t, read, 4)
	params = map[string]any{
		"files": []any{
			map[string]any{
				"path":  mainPath,
				"hunks": []any{map[string]any{"at": returnAnchor, "delete": 1, "insert": []any{"\treturn \"oops\""}}},
			},
		},
		"verify":     map[string]any{"build": true, "tests": true},
		"timeout_ms": 60000,
	}
	res = pt.ExecuteApproved(context.Background(), params, dir)
	if res.Success {
		t.Fatalf("compile-error patch should fail verification: %s", res.Output)
	}
	if res.Error != "patch applied, verification failed" {
		t.Fatalf("error = %q", res.Error)
	}
	if !strings.Contains(res.Output, "Patched "+mainPath) || !strings.Contains(res.Output, "verify failed") {
		t.Fatalf("output = %q", res.Output)
	}
	if !strings.Contains(res.FormatForLLM(), "Error: patch applied, verification failed") {
		t.Fatalf("FormatForLLM = %q", res.FormatForLLM())
	}
	if body, _ := os.ReadFile(mainPath); !strings.Contains(string(body), `return "oops"`) {
		t.Fatalf("patch was not applied before verify: %q", body)
	}
	details = res.Details.(toolresult.PatchDetails)
	v = details.Verify
	if v == nil || v.OK || v.Build.Status != "failed" || v.Tests.Status != "skipped" || len(v.Diagnostics) == 0 {
		t.Fatalf("verify details = %+v", v)
	}
	d := v.Diagnostics[0]
	if d.Path != "main.go" || d.Line != 4 || d.Signature != "func value() int" || len(d.Context) == 0 {
		t.Fatalf("diagnostic = %+v", d)
	}
	if len(v.Diagnostics[0].Context) > 11 {
		t.Fatalf("diagnostic context not bounded: %d lines", len(v.Diagnostics[0].Context))
	}
}
