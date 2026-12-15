package importcompat

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/genai-io/san/internal/infra/markdown"
	"gopkg.in/yaml.v3"
)

func parseFrontmatter(data []byte) (map[string]any, string, error) {
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	fm, body, err := markdown.SplitFrontmatter(src)
	if err != nil {
		return nil, src, err
	}
	fields := map[string]any{}
	if strings.TrimSpace(fm) != "" {
		if err := yaml.Unmarshal([]byte(fm), &fields); err != nil {
			return nil, body, err
		}
	}
	return fields, body, nil
}

func renderFrontmatterDoc(front any, body string) []byte {
	frontBytes, err := yaml.Marshal(front)
	if err != nil {
		frontBytes = nil
	}
	var b bytes.Buffer
	if len(bytes.TrimSpace(frontBytes)) > 0 {
		b.WriteString("---\n")
		b.Write(frontBytes)
		if !bytes.HasSuffix(frontBytes, []byte("\n")) {
			b.WriteByte('\n')
		}
		b.WriteString("---\n\n")
	}
	body = strings.TrimSpace(body)
	if body != "" {
		b.WriteString(body)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func stringField(fields map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := fields[key]; ok {
			switch x := v.(type) {
			case string:
				if strings.TrimSpace(x) != "" {
					return strings.TrimSpace(x)
				}
			case fmt.Stringer:
				return strings.TrimSpace(x.String())
			case int, int64, float64, bool:
				return fmt.Sprint(x)
			}
		}
	}
	return ""
}

func boolField(fields map[string]any, keys ...string) (bool, bool) {
	for _, key := range keys {
		if v, ok := fields[key]; ok {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

func intField(fields map[string]any, keys ...string) int {
	for _, key := range keys {
		if v, ok := fields[key]; ok {
			switch x := v.(type) {
			case int:
				return x
			case int64:
				return int(x)
			case float64:
				return int(x)
			}
		}
	}
	return 0
}

// stringList accepts a YAML/JSON sequence, a comma-separated string, or (when
// spaceSeparated) a whitespace-separated string.
func stringList(v any, commaSeparated bool) []string {
	if v == nil {
		return nil
	}
	var out []string
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range x {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		sep := " "
		if commaSeparated {
			sep = ","
		}
		for _, part := range strings.FieldsFunc(x, func(r rune) bool {
			return sep == "," && r == ',' || sep == " " && (r == ' ' || r == '\t' || r == '\n' || r == '\r')
		}) {
			if strings.TrimSpace(part) != "" {
				out = append(out, strings.TrimSpace(part))
			}
		}
	}
	return out
}

// unquoteYAMLMap normalizes YAML maps that came through yaml.v3 with string keys.
func rawFrontmatterString(data []byte, keys ...string) string {
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	fm, _, err := markdown.SplitFrontmatter(src)
	if err != nil || strings.TrimSpace(fm) == "" {
		return ""
	}
	for line := range strings.SplitSeq(fm, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		for _, wanted := range keys {
			if key == wanted {
				value = strings.TrimSpace(value)
				value = strings.Trim(value, `"'`)
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}
