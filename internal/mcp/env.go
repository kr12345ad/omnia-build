package mcp

import (
	"os"
	"strings"

	"github.com/genai-io/san/internal/infra/secret"
)

// ExpandServerConfig expands ${VAR} and ${VAR:-default} references in the
// string fields of an MCP server config. Imported Claude Code, Codex, and
// OpenCode servers use these references for credentials and paths; they are
// resolved against the process environment first and San's secret store second.
// A literal dollar-brace sequence can be escaped as \${VAR}.
func ExpandServerConfig(config ServerConfig) ServerConfig {
	return expandServerConfigWith(config, resolveEnv)
}

func resolveEnv(name string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return secret.Resolve(name)
}

func expandServerConfigWith(config ServerConfig, lookup func(string) string) ServerConfig {
	config.Command = expandEnvString(config.Command, lookup)
	if len(config.Args) > 0 {
		args := make([]string, len(config.Args))
		for i, arg := range config.Args {
			args[i] = expandEnvString(arg, lookup)
		}
		config.Args = args
	}
	if len(config.Env) > 0 {
		env := make(map[string]string, len(config.Env))
		for key, value := range config.Env {
			env[key] = expandEnvString(value, lookup)
		}
		config.Env = env
	}
	config.URL = expandEnvString(config.URL, lookup)
	if len(config.Headers) > 0 {
		headers := make(map[string]string, len(config.Headers))
		for key, value := range config.Headers {
			headers[key] = expandEnvString(value, lookup)
		}
		config.Headers = headers
	}
	return config
}

// expandEnvString scans s for ${...} expressions. Only braced expressions are
// recognized so shell fragments passed as arguments (for example a script with
// positional $1) stay untouched. Supported forms:
//
//	${VAR}            value, or empty when unset
//	${VAR:-default}   value, or default when unset or empty
//	${VAR-default}    value, or default when unset or empty
//
// The default text is expanded recursively. A backslash before "${" escapes
// the expression and emits it literally.
func expandEnvString(s string, lookup func(string) string) string {
	if !strings.Contains(s, "${") {
		return strings.ReplaceAll(s, `\$`, `$`)
	}
	return expandEnvDepth(s, lookup, 0)
}

func expandEnvDepth(s string, lookup func(string) string, depth int) string {
	if depth > 8 || !strings.Contains(s, "${") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			// Escaped expression: emit literally, without the backslash.
			b.WriteString("${")
			i += 3
			continue
		}
		if s[i] != '$' || i+1 >= len(s) || s[i+1] != '{' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := findEnvExprEnd(s, i+2)
		if end < 0 {
			b.WriteString(s[i:])
			break
		}
		inner := s[i+2 : end]
		name, fallback, hasFallback := splitEnvExpression(inner)
		if !validEnvName(name) {
			b.WriteString(s[i : end+1])
			i = end + 1
			continue
		}
		value := ""
		if lookup != nil {
			value = lookup(name)
		}
		if value == "" && hasFallback {
			value = expandEnvDepth(fallback, lookup, depth+1)
		}
		b.WriteString(value)
		i = end + 1
	}
	return b.String()
}

// findEnvExprEnd returns the index of the '}' closing the ${ expression whose
// body starts at start. Nested ${...} expressions (for example inside a
// default value) are balanced.
func findEnvExprEnd(s string, start int) int {
	depth := 1
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			depth++
			i++
			continue
		}
		if s[i] == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitEnvExpression(inner string) (name, fallback string, hasFallback bool) {
	if idx := strings.Index(inner, ":-"); idx >= 0 {
		return inner[:idx], inner[idx+2:], true
	}
	if idx := strings.IndexByte(inner, '-'); idx >= 0 {
		return inner[:idx], inner[idx+1:], true
	}
	return inner, "", false
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 {
			if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
				return false
			}
			continue
		}
		if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
