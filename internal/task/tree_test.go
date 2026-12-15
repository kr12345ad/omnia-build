package task

import (
	"context"
	"testing"
)

func TestNestedAgentTaskTreeLinks(t *testing.T) {
	pool := NewRunSet()
	ctx := WithSessionID(context.Background(), "root-session")
	root := pool.CreateAgentTask("root", "Reviewer", "root work", ctx, nil)
	child := pool.CreateNestedAgentTask("child", "root", "Tester", "child work", ctx, nil)
	grandchild := pool.CreateForegroundNestedAgentTask("grand", "child", "Scout", "grand work", ctx, nil)

	if got := root.GetStatus().ParentAgentTaskID; got != "" {
		t.Fatalf("root ParentAgentTaskID = %q", got)
	}
	if got := child.GetStatus().ParentAgentTaskID; got != "root" {
		t.Fatalf("child ParentAgentTaskID = %q, want root", got)
	}
	if got := grandchild.GetStatus().ParentAgentTaskID; got != "child" {
		t.Fatalf("grandchild ParentAgentTaskID = %q, want child", got)
	}
	if got := child.GetStatus().ParentSessionID; got != "root-session" {
		t.Fatalf("nested task session = %q, want root-session", got)
	}
	if list := pool.List(); len(list) != 3 {
		t.Fatalf("task list = %d, want 3", len(list))
	}
}
