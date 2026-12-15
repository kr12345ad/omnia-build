package importcompat

import (
	"bytes"
	"fmt"
)

// stripJSONC removes // and /* */ comments and trailing commas while
// preserving string contents, producing strict JSON for encoding/json.
func stripJSONC(data []byte) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(data) {
			if data[i+1] == '/' {
				i += 2
				for i < len(data) && data[i] != '\n' {
					i++
				}
				if i < len(data) {
					out.WriteByte('\n')
				}
				continue
			}
			if data[i+1] == '*' {
				i += 2
				closed := false
				for i+1 < len(data) {
					if data[i] == '*' && data[i+1] == '/' {
						i++
						closed = true
						break
					}
					if data[i] == '\n' {
						out.WriteByte('\n')
					}
					i++
				}
				if !closed {
					return nil, fmt.Errorf("unterminated block comment")
				}
				continue
			}
		}
		out.WriteByte(c)
	}
	if inString {
		return nil, fmt.Errorf("unterminated string")
	}
	// Strip trailing commas before } or ] outside strings.
	cleaned := out.Bytes()
	var result bytes.Buffer
	result.Grow(len(cleaned))
	inString = false
	escaped = false
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if inString {
			result.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			result.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(cleaned) {
				switch cleaned[j] {
				case ' ', '\t', '\r', '\n':
					j++
					continue
				}
				break
			}
			if j < len(cleaned) && (cleaned[j] == '}' || cleaned[j] == ']') {
				continue
			}
		}
		result.WriteByte(c)
	}
	return bytes.TrimSpace(result.Bytes()), nil
}
