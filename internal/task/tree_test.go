package task

import (
	"context"
	"testing"
)

type treeObserver struct {
	created   []string
	completed []string
}

func (o *treeObserver) AgentTreeCreated(info TaskInfo)   { o.created = append(o.created, info.ID) }
func (o *treeObserver) AgentTreeCompleted(info TaskInfo) { o.completed = append(o.completed, info.ID) }

func TestAgentTreeObserverNotifiesNestedTasksOnly(t *testing.T) {
	var observer treeObserver
	SetAgentTreeHandler(&observer)
	t.Cleanup(func() { SetAgentTreeHandler(nil) })

	pool := NewRunSet()
	ctx := WithSessionID(context.Background(), "tree-session")
	root := pool.CreateAgentTask("root", "Reviewer", "root", ctx, nil)
	child := pool.CreateNestedAgentTask("child", "root", "Tester", "child", ctx, nil)
	grand := pool.CreateForegroundNestedAgentTask("grand", "child", "Scout", "grand", ctx, nil)
	t.Cleanup(func() {
		_ = root.Stop()
		_ = child.Stop()
		_ = grand.Stop()
	})

	if len(observer.created) != 2 || observer.created[0] != "child" || observer.created[1] != "grand" {
		t.Fatalf("created notifications = %v, want [child grand]", observer.created)
	}
	child.Complete(nil)
	grand.Complete(nil)
	if len(observer.completed) != 2 || observer.completed[0] != "child" || observer.completed[1] != "grand" {
		t.Fatalf("completed notifications = %v, want [child grand]", observer.completed)
	}
}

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
