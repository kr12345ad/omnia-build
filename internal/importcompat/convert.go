package importcompat

import (
	"fmt"
	"strings"
)

// SettingsPatch is a partial San settings.json update. Fields are merged
// additively where San's own settings loader merges additively.
type SettingsPatch struct {
	Model         string
	SubagentModel string
	DefaultMode   string
	Allow         []string
	Ask           []string
	Deny          []string
	Env           map[string]string
	DisabledTools map[string]bool
	Hooks         map[string][]HookGroup
}

func (s SettingsPatch) empty() bool {
	return s.Model == "" && s.SubagentModel == "" && s.DefaultMode == "" &&
		len(s.Allow) == 0 && len(s.Ask) == 0 && len(s.Deny) == 0 &&
		len(s.Env) == 0 && len(s.DisabledTools) == 0 && len(s.Hooks) == 0
}

// HookGroup and HookHandler mirror San's settings.json hooks schema.
type HookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []HookHandler `json:"hooks,omitempty"`
}

type HookHandler struct {
	Type           string            `json:"type"`
	Command        string            `json:"command,omitempty"`
	Prompt         string            `json:"prompt,omitempty"`
	URL            string            `json:"url,omitempty"`
	If             string            `json:"if,omitempty"`
	Shell          string            `json:"shell,omitempty"`
	Model          string            `json:"model,omitempty"`
	Async          bool              `json:"async,omitempty"`
	AsyncRewake    bool              `json:"asyncRewake,omitempty"`
	Timeout        int               `json:"timeout,omitempty"`
	StatusMessage  string            `json:"statusMessage,omitempty"`
	Once           bool              `json:"once,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	AllowedEnvVars []string          `json:"allowedEnvVars,omitempty"`
}

// MCPServer is San's mcp.json server shape.
type MCPServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

var supportedHookEvents = map[string]bool{
	"SessionStart": true, "SessionEnd": true, "UserPromptSubmit": true,
	"PreToolUse": true, "PostToolUse": true, "PostToolUseFailure": true,
	"PermissionRequest": true, "PermissionDenied": true,
	"Stop": true, "StopFailure": true, "Notification": true,
	"SubagentStart": true, "SubagentStop": true, "Setup": true,
	"TaskCreated": true, "TaskCompleted": true, "ConfigChange": true,
	"InstructionsLoaded": true, "CwdChanged": true, "FileChanged": true,
	"PreCompact": true, "PostCompact": true,
	"WorktreeCreate": true, "WorktreeRemove": true,
}

// convertHookEvents translates the Claude-family hooks object into San hook
// groups. matcherRewrite may adapt source-specific tool matcher names.
func convertHookEvents(p *planner, origin string, raw map[string]any, matcherRewrite func(string) string, commandRewrite func(string) string) map[string][]HookGroup {
	if len(raw) == 0 {
		return nil
	}
	out := map[string][]HookGroup{}
	for _, event := range sortedKeys(raw) {
		if !supportedHookEvents[event] {
			p.warn("skipped %s hook %q: event is not supported by San", origin, event)
			continue
		}
		groupsRaw := asAnySlice(raw[event])
		if len(groupsRaw) == 0 {
			continue
		}
		var groups []HookGroup
		for _, groupAny := range groupsRaw {
			groupMap := asStringMap(groupAny)
			if groupMap == nil {
				continue
			}
			matcher := stringField(groupMap, "matcher")
			if matcherRewrite != nil {
				matcher = matcherRewrite(matcher)
			}
			handlersRaw := asAnySlice(groupMap["hooks"])
			var handlers []HookHandler
			for _, h := range handlersRaw {
				hm := asStringMap(h)
				if hm == nil {
					continue
				}
				handler, ok := convertHookHandler(hm, commandRewrite)
				if !ok {
					typ := stringField(hm, "type")
					p.warn("skipped %s hook %q handler type %q: not supported by San", origin, event, typ)
					continue
				}
				handlers = append(handlers, handler)
			}
			if len(handlers) > 0 {
				groups = append(groups, HookGroup{Matcher: matcher, Hooks: handlers})
			}
		}
		if len(groups) > 0 {
			out[event] = groups
		}
	}
	return out
}

func convertHookHandler(m map[string]any, commandRewrite func(string) string) (HookHandler, bool) {
	typ := strings.ToLower(strings.TrimSpace(stringField(m, "type")))
	if typ == "" && stringField(m, "command") != "" {
		typ = "command"
	}
	handler := HookHandler{
		Type:          typ,
		If:            stringField(m, "if"),
		Shell:         stringField(m, "shell"),
		StatusMessage: stringField(m, "statusMessage", "status_message"),
		Timeout:       intField(m, "timeout"),
		Model:         stringField(m, "model"),
	}
	if v, ok := boolField(m, "async"); ok {
		handler.Async = v
	}
	if v, ok := boolField(m, "asyncRewake", "async_rewake"); ok {
		handler.AsyncRewake = v
	}
	if v, ok := boolField(m, "once"); ok {
		handler.Once = v
	}
	switch typ {
	case "command":
		command := stringField(m, "command")
		args := stringList(m["args"], false)
		if len(args) > 0 {
			parts := make([]string, 0, len(args)+1)
			parts = append(parts, shellQuote(command))
			for _, arg := range args {
				parts = append(parts, shellQuote(arg))
			}
			command = strings.Join(parts, " ")
		}
		if commandRewrite != nil {
			command = commandRewrite(command)
		}
		if strings.TrimSpace(command) == "" {
			return HookHandler{}, false
		}
		handler.Command = command
	case "http":
		handler.URL = stringField(m, "url")
		if handler.URL == "" {
			return HookHandler{}, false
		}
		handler.Headers = stringMapFromAny(mapFromAny(m["headers"]))
		handler.AllowedEnvVars = stringList(m["allowedEnvVars"], false)
	case "prompt":
		handler.Prompt = stringField(m, "prompt")
		if handler.Prompt == "" {
			return HookHandler{}, false
		}
	case "agent":
		handler.Prompt = stringField(m, "prompt")
		if handler.Prompt == "" {
			return HookHandler{}, false
		}
	default:
		return HookHandler{}, false
	}
	return handler, true
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\'' || r == '"' || r == '\\' || r == '$' || r == '`' || r == ';' || r == '&' || r == '|' || r == '<' || r == '>' || r == '(' || r == ')' || r == '*' || r == '?' || r == '[' || r == ']'
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func normalizeHookMatcher(matcher string) string {
	matcher = strings.TrimSpace(matcher)
	if matcher == "" || matcher == "*" {
		return matcher
	}
	// Claude/Codex allow comma-separated exact matchers in addition to pipes;
	// San treats the matcher as one regex, so rewrite simple comma lists.
	if strings.Contains(matcher, ",") && !strings.ContainsAny(matcher, `[](){}^$+?\`) {
		parts := strings.Split(matcher, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return strings.Join(parts, "|")
	}
	return matcher
}

func asAnySlice(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case []map[string]any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out
	case []HookGroup:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out
	default:
		return nil
	}
}

func asStringMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	}
	// BurntSushi TOML inline tables may decode into map[string]any already;
	// JSON numbers stay float64.
	return nil
}

func stringMapFromAny(m map[string]any) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for _, k := range sortedKeys(m) {
		switch v := m[k].(type) {
		case string:
			out[k] = v
		case []byte:
			out[k] = string(v)
		default:
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}

func stringMapRaw(v any) map[string]string {
	m := asStringMap(v)
	if m == nil {
		return nil
	}
	return stringMapFromAny(m)
}

func mergeStringMaps(maps ...map[string]string) map[string]string {
	var out map[string]string
	for _, m := range maps {
		for k, v := range m {
			if out == nil {
				out = map[string]string{}
			}
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	return out
}
