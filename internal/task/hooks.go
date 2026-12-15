package task

import (
	"sync"
)

// LifecycleHandler receives task lifecycle notifications. The app layer
// installs a handler that fires hooks, updates the tracker, and publishes
// events to the Hub.
type LifecycleHandler interface {
	TaskCreated(info TaskInfo)
	TaskCompleted(info TaskInfo)
}

var taskHandler struct {
	mu      sync.RWMutex
	handler LifecycleHandler
}

// SetLifecycleHandler installs or clears the task lifecycle handler.
func SetLifecycleHandler(h LifecycleHandler) {
	taskHandler.mu.Lock()
	defer taskHandler.mu.Unlock()
	taskHandler.handler = h
}

// notifyTaskCreated announces a task the run set has just taken ownership of.
//
// Callers must release the run set lock first, as notifyTaskCompleted's callers
// already do. The handler builds the task's tracker entry, so this reaches the
// todo store's lock — and that store takes the run set's lock in the other
// direction when it reconciles orphaned entries against live tasks. Notifying
// under the run set lock closes that cycle into a deadlock.
func notifyTaskCreated(info TaskInfo) {
	taskHandler.mu.RLock()
	h := taskHandler.handler
	taskHandler.mu.RUnlock()
	if h != nil {
		h.TaskCreated(info)
	}
}

func notifyTaskCompleted(info TaskInfo) {
	taskHandler.mu.RLock()
	h := taskHandler.handler
	taskHandler.mu.RUnlock()
	if h != nil {
		h.TaskCompleted(info)
	}
}

// AgentTreeHandler receives create/complete notifications for nested agent
// tasks (those with a ParentAgentTaskID), including foreground nested agents
// that intentionally do not publish ordinary background task lifecycle events.
type AgentTreeHandler interface {
	AgentTreeCreated(info TaskInfo)
	AgentTreeCompleted(info TaskInfo)
}

var agentTreeHandler struct {
	mu      sync.RWMutex
	handler AgentTreeHandler
}

// SetAgentTreeHandler installs or clears the nested-agent tree observer.
func SetAgentTreeHandler(h AgentTreeHandler) {
	agentTreeHandler.mu.Lock()
	defer agentTreeHandler.mu.Unlock()
	agentTreeHandler.handler = h
}

func notifyAgentTreeCreated(info TaskInfo) {
	agentTreeHandler.mu.RLock()
	h := agentTreeHandler.handler
	agentTreeHandler.mu.RUnlock()
	if h != nil {
		h.AgentTreeCreated(info)
	}
}

func notifyAgentTreeCompleted(info TaskInfo) {
	agentTreeHandler.mu.RLock()
	h := agentTreeHandler.handler
	agentTreeHandler.mu.RUnlock()
	if h != nil {
		h.AgentTreeCompleted(info)
	}
}
