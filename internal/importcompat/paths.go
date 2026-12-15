package importcompat

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/genai-io/san/internal/infra/confdir"
)

func projectRoot(cwd string) string {
	abs := normalizePath(cwd)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return confdir.RepoRoot(abs)
}

func localDir(cwd string) string {
	abs := normalizePath(cwd)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return confdir.LocalDir(abs)
}

func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

func existingFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func existingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// sanitizeName converts a source identifier into a San command/skill/agent
// name that is safe in slash commands and filesystem paths.
func sanitizeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '_' || r == '-' || r == ' ' || r == '/' || r == ':' || r == '.':
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// uniqueRuleFilename produces a deterministic, collision-free markdown file
// name for imported instruction fragments.
func uniqueRuleFilename(prefix, hint string, index int) string {
	slug := sanitizeName(hint)
	if slug == "" {
		slug = sanitizeName(prefix)
	}
	if slug == "" {
		slug = "instructions"
	}
	if index > 0 {
		return slug + "-" + intString(index) + ".md"
	}
	return slug + ".md"
}

func intString(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
