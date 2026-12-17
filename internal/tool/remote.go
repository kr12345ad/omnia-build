package tool

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/tool/toolresult"
)

// RemoteComputer is a paired computer reachable through the remote peer
// transport. The tool package keeps its own minimal shape so it does not
// depend on the remote transport implementation.
type RemoteComputer struct {
	ID       string
	Name     string
	Platform string
	CWD      string
}

// RemoteRouter exposes paired computers and executes tools on them. The
// remote package provides an implementation; tests may install fakes.
type RemoteRouter interface {
	RemoteComputers() []RemoteComputer
	RemoteCall(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error)
}

var (
	remoteRouterMu sync.RWMutex
	remoteRouter   RemoteRouter
)

// SetRemoteRouter installs the process-wide remote router consulted when
// building tool schemas and executing tool calls with a computer parameter.
// Nil disables remote tool routing entirely.
func SetRemoteRouter(router RemoteRouter) {
	remoteRouterMu.Lock()
	remoteRouter = router
	remoteRouterMu.Unlock()
}

// GetRemoteRouter returns the installed remote router, if any.
func GetRemoteRouter() RemoteRouter {
	remoteRouterMu.RLock()
	defer remoteRouterMu.RUnlock()
	return remoteRouter
}

// RemoteComputers returns the currently connected paired computers.
func RemoteComputers() []RemoteComputer {
	router := GetRemoteRouter()
	if router == nil {
		return nil
	}
	computers := router.RemoteComputers()
	out := make([]RemoteComputer, 0, len(computers))
	for _, c := range computers {
		if strings.TrimSpace(c.Name) == "" && strings.TrimSpace(c.ID) == "" {
			continue
		}
		out = append(out, c)
	}
	return out
}

// HasRemoteComputers reports whether at least one paired computer is connected.
func HasRemoteComputers() bool {
	return len(RemoteComputers()) > 0
}

// RemoteSignature is a stable summary of the connected remote computers used
// by hosts to detect when tool schemas need rebuilding.
func RemoteSignature() string {
	computers := RemoteComputers()
	if len(computers) == 0 {
		return ""
	}
	sort.Slice(computers, func(i, j int) bool {
		if computers[i].Name != computers[j].Name {
			return computers[i].Name < computers[j].Name
		}
		return computers[i].ID < computers[j].ID
	})
	var b strings.Builder
	for i, c := range computers {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(c.ID)
		b.WriteByte('=')
		b.WriteString(c.Name)
		b.WriteByte('@')
		b.WriteString(c.Platform)
		b.WriteByte('@')
		b.WriteString(c.CWD)
	}
	return b.String()
}

// IsRemoteCapableTool reports whether a built-in tool can run on a paired
// computer. Session-local and interactive tools stay local.
func IsRemoteCapableTool(name string) bool {
	switch name {
	case ToolRead, ToolLSP, ToolWebFetch, ToolWebSearch,
		ToolEdit, ToolWrite, ToolPatch,
		ToolBash, ToolPowerShell:
		return true
	default:
		return false
	}
}

// RemoteComputerFromInput extracts a non-empty "computer" tool parameter.
func RemoteComputerFromInput(input map[string]any) (string, bool) {
	if input == nil {
		return "", false
	}
	raw, ok := input["computer"]
	if !ok {
		return "", false
	}
	name, ok := raw.(string)
	if !ok {
		return "", false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	return name, true
}

// addRemoteComputerParameters makes the optional "computer" parameter visible
// only while paired computers are connected. When none are paired, schemas
// stay byte-for-byte identical to the local-only toolset.
func addRemoteComputerParameters(schemas []core.ToolSchema) []core.ToolSchema {
	computers := RemoteComputers()
	if len(computers) == 0 {
		return schemas
	}
	names := make([]string, 0, len(computers))
	seen := make(map[string]bool, len(computers))
	unique := true
	labels := make([]string, 0, len(computers))
	for _, c := range computers {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = c.ID
		}
		if seen[name] {
			unique = false
		}
		seen[name] = true
		names = append(names, name)
		label := name
		if c.Platform != "" {
			label += " (" + c.Platform + ")"
		}
		labels = append(labels, label)
	}
	description := "Optional paired computer to run this tool on instead of this computer. Omit to run locally. Available: " + strings.Join(labels, ", ")
	for i := range schemas {
		if !IsRemoteCapableTool(schemas[i].Name) {
			continue
		}
		def, ok := schemas[i].Definition.(map[string]any)
		if !ok {
			continue
		}
		props, ok := def["properties"].(map[string]any)
		if !ok {
			continue
		}
		clonedDef := cloneStringAnyMap(def)
		clonedProps := cloneStringAnyMap(props)
		prop := map[string]any{
			"type":        "string",
			"description": description,
		}
		if unique && len(names) > 0 {
			prop["enum"] = append([]string(nil), names...)
		}
		clonedProps["computer"] = prop
		clonedDef["properties"] = clonedProps
		schemas[i].Definition = clonedDef
	}
	return schemas
}

func cloneStringAnyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
