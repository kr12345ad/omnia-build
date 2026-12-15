package shellengine

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// runFastPath executes simple read-only commands (ls, find, grep, cat, wc,
// head) in-process with no subprocess. It returns handled=false when the
// command contains shell metacharacters, uses unsupported flags/forms, or is
// not one of the fast-path commands; the caller then runs it in the shell.
// Command-level failures (missing files, no grep matches) are reported through
// the Result's ExitCode/Stderr, matching the shell path.
func runFastPath(dir, command string, maxOutput int) (rawResult, bool) {
	words, ok := parseSimpleCommand(command)
	if !ok || len(words) == 0 || isAssignmentWord(words[0]) {
		return rawResult{}, false
	}
	limit := rawCaptureLimit(maxOutput)
	outBuf := newCaptureBuffer(limit)
	errBuf := newCaptureBuffer(limit)
	fc := &fastCtx{dir: dir, out: outBuf, err: errBuf}

	var exitCode int
	var handled bool
	switch words[0] {
	case "ls":
		exitCode, handled = fastLS(fc, words[1:])
	case "cat":
		exitCode, handled = fastCat(fc, words[1:])
	case "grep":
		exitCode, handled = fastGrep(fc, words[1:])
	case "find":
		exitCode, handled = fastFind(fc, words[1:])
	case "wc":
		exitCode, handled = fastWC(fc, words[1:])
	case "head":
		exitCode, handled = fastHead(fc, words[1:])
	default:
		return rawResult{}, false
	}
	if !handled {
		return rawResult{}, false
	}
	return rawResult{
		command:      command,
		exitCode:     exitCode,
		stdoutRaw:    outBuf.String(),
		stderrRaw:    errBuf.String(),
		rawTruncated: outBuf.Truncated() || errBuf.Truncated(),
		fastPath:     true,
	}, true
}

type fastCtx struct {
	dir string
	out io.Writer
	err io.Writer
}

func (fc *fastCtx) resolve(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(fc.dir, name)
}

func errnoMessage(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	msg := err.Error()
	if msg == "" {
		return msg
	}
	return strings.ToUpper(msg[:1]) + msg[1:]
}

// parseSimpleCommand splits command into words like a POSIX shell would for
// plain arguments (quotes, backslash escapes) and reports ok=false when any
// unquoted shell metacharacter, expansion, redirection, or newline appears.
func parseSimpleCommand(command string) ([]string, bool) {
	var words []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(command); {
		c := command[i]
		switch c {
		case ' ', '\t':
			flush()
			i++
		case '\n', '\r':
			return nil, false
		case '\'':
			i++
			closed := false
			for i < len(command) {
				ch := command[i]
				if ch == '\'' {
					i++
					closed = true
					break
				}
				if ch == '\n' || ch == '\r' {
					return nil, false
				}
				cur.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, false
			}
			inWord = true
		case '"':
			i++
			closed := false
			for i < len(command) {
				ch := command[i]
				if ch == '"' {
					i++
					closed = true
					break
				}
				if ch == '\n' || ch == '\r' || ch == '$' || ch == '`' {
					return nil, false
				}
				if ch == '\\' {
					if i+1 >= len(command) {
						return nil, false
					}
					next := command[i+1]
					switch next {
					case '"', '\\', '$', '`':
						cur.WriteByte(next)
						i += 2
					default:
						cur.WriteByte('\\')
						i++
					}
					continue
				}
				cur.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, false
			}
			inWord = true
		case '\\':
			if i+1 >= len(command) {
				return nil, false
			}
			next := command[i+1]
			if next == '\n' || next == '\r' {
				return nil, false
			}
			cur.WriteByte(next)
			inWord = true
			i += 2
		default:
			if c < 0x20 || shellMeta[c] {
				return nil, false
			}
			cur.WriteByte(c)
			inWord = true
			i++
		}
	}
	flush()
	if len(words) == 0 {
		return nil, false
	}
	return words, true
}

var shellMeta = [256]bool{
	'|': true, '&': true, ';': true, '<': true, '>': true, '(': true, ')': true,
	'$': true, '`': true, '*': true, '?': true, '[': true, ']': true, '{': true,
	'}': true, '~': true, '!': true, '#': true,
}

func isAssignmentWord(word string) bool {
	idx := strings.IndexByte(word, '=')
	if idx <= 0 {
		return false
	}
	name := word[:idx]
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		digit := c >= '0' && c <= '9'
		if i == 0 && !letter {
			return false
		}
		if i > 0 && !letter && !digit {
			return false
		}
	}
	return true
}

// ---- ls ----

func fastLS(fc *fastCtx, args []string) (int, bool) {
	showAll, almostAll := false, false
	var operands []string
	parsing := true
	for _, arg := range args {
		if parsing && arg == "--" {
			parsing = false
			continue
		}
		if parsing && strings.HasPrefix(arg, "-") && arg != "-" {
			for _, ch := range arg[1:] {
				switch ch {
				case 'a':
					showAll, almostAll = true, false
				case 'A':
					showAll, almostAll = false, true
				case '1':
				default:
					return 0, false
				}
			}
			continue
		}
		if arg == "" || arg == "-" {
			return 0, false
		}
		operands = append(operands, arg)
	}
	if len(operands) == 0 {
		operands = []string{"."}
	}

	type operand struct {
		name  string
		isDir bool
	}
	var files []operand
	var dirs []operand
	exit := 0
	errorExit := lsErrorExit()
	for _, name := range operands {
		info, err := os.Stat(fc.resolve(name))
		if err != nil {
			fmt.Fprintf(fc.err, "ls: %s: %s\n", name, errnoMessage(err))
			exit = errorExit
			continue
		}
		if info.IsDir() {
			dirs = append(dirs, operand{name: name, isDir: true})
		} else {
			files = append(files, operand{name: name})
		}
	}
	// The shell sorts operands by name within the file and directory groups.
	sortOperands := func(ops []operand) {
		for i := 1; i < len(ops); i++ {
			for j := i; j > 0 && ops[j].name < ops[j-1].name; j-- {
				ops[j], ops[j-1] = ops[j-1], ops[j]
			}
		}
	}
	sortOperands(files)
	sortOperands(dirs)
	listDir := func(o operand) bool {
		f, err := os.Open(fc.resolve(o.name))
		if err != nil {
			fmt.Fprintf(fc.err, "ls: %s: %s\n", o.name, errnoMessage(err))
			exit = errorExit
			return false
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			fmt.Fprintf(fc.err, "ls: %s: %s\n", o.name, errnoMessage(err))
			exit = errorExit
			return false
		}
		// os.File.ReadDir(-1) does not guarantee sorted order; sort by name.
		sortDirEntries(entries)
		if showAll {
			fmt.Fprintln(fc.out, ".")
			fmt.Fprintln(fc.out, "..")
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") && !showAll && !almostAll {
				continue
			}
			fmt.Fprintln(fc.out, name)
		}
		return true
	}

	if len(operands) == 1 && len(dirs) == 0 && len(files) == 1 {
		fmt.Fprintln(fc.out, files[0].name)
		return exit, true
	}
	if len(operands) == 1 && len(dirs) == 1 {
		listDir(dirs[0])
		return exit, true
	}
	// Multiple operands: files first, then each directory with a header,
	// sections separated by a blank line.
	var sections []string
	if len(files) > 0 {
		var b strings.Builder
		for _, f := range files {
			b.WriteString(f.name)
			b.WriteByte('\n')
		}
		sections = append(sections, b.String())
	}
	for _, d := range dirs {
		var b strings.Builder
		b.WriteString(d.name)
		b.WriteString(":\n")
		entries, err := os.ReadDir(fc.resolve(d.name))
		if err != nil {
			fmt.Fprintf(fc.err, "ls: %s: %s\n", d.name, errnoMessage(err))
			exit = errorExit
			continue
		}
		if showAll {
			b.WriteString(".\n..\n")
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") && !showAll && !almostAll {
				continue
			}
			b.WriteString(name)
			b.WriteByte('\n')
		}
		sections = append(sections, b.String())
	}
	fmt.Fprint(fc.out, strings.Join(sections, "\n"))
	return exit, true
}

// lsErrorExit matches the host ls convention: BSD ls (macOS) exits 1 on
// operand errors, GNU ls exits 2.
func lsErrorExit() int {
	if runtime.GOOS == "darwin" {
		return 1
	}
	return 2
}

func sortDirEntries(entries []os.DirEntry) {
	// Simple insertion sort keeps this dependency-free and is fast for typical
	// directory sizes; entries compare by byte-wise name like ls in C locale.
	for i := 1; i < len(entries); i++ {
		for j := i; j > 0 && entries[j].Name() < entries[j-1].Name(); j-- {
			entries[j], entries[j-1] = entries[j-1], entries[j]
		}
	}
}

// ---- cat ----

func fastCat(fc *fastCtx, args []string) (int, bool) {
	number := false
	var files []string
	parsing := true
	for _, arg := range args {
		if parsing && arg == "--" {
			parsing = false
			continue
		}
		if parsing && strings.HasPrefix(arg, "-") && arg != "-" {
			switch arg {
			case "-n":
				number = true
			default:
				return 0, false
			}
			continue
		}
		if arg == "-" || arg == "" {
			return 0, false
		}
		files = append(files, arg)
	}
	if len(files) == 0 {
		return 0, false
	}
	exit := 0
	lineNo := 1
	for _, name := range files {
		path := fc.resolve(name)
		info, err := os.Stat(path)
		if err != nil {
			fmt.Fprintf(fc.err, "cat: %s: %s\n", name, errnoMessage(err))
			exit = 1
			continue
		}
		if info.IsDir() {
			fmt.Fprintf(fc.err, "cat: %s: Is a directory\n", name)
			exit = 1
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(fc.err, "cat: %s: %s\n", name, errnoMessage(err))
			exit = 1
			continue
		}
		if number {
			r := bufio.NewReader(f)
			for {
				line, rerr := r.ReadString('\n')
				if len(line) > 0 {
					fmt.Fprintf(fc.out, "%6d\t%s", lineNo, line)
					lineNo++
				}
				if rerr != nil {
					if rerr != io.EOF {
						fmt.Fprintf(fc.err, "cat: %s: %s\n", name, errnoMessage(rerr))
						exit = 1
					}
					break
				}
			}
		} else if _, err := io.Copy(fc.out, f); err != nil {
			fmt.Fprintf(fc.err, "cat: %s: %s\n", name, errnoMessage(err))
			exit = 1
		}
		_ = f.Close()
	}
	return exit, true
}

// ---- grep ----

type grepOptions struct {
	ignoreCase       bool
	lineNumber       bool
	recursive        bool
	filesWithMatches bool
	count            bool
	invert           bool
	fixed            bool
	extended         bool
	withFilename     bool
	noFilename       bool
	suppressErrors   bool
}

func fastGrep(fc *fastCtx, args []string) (int, bool) {
	var opts grepOptions
	var positional []string
	parsing := true
	for _, arg := range args {
		if parsing && arg == "--" {
			parsing = false
			continue
		}
		if parsing && strings.HasPrefix(arg, "-") && arg != "-" {
			for _, ch := range arg[1:] {
				switch ch {
				case 'i':
					opts.ignoreCase = true
				case 'n':
					opts.lineNumber = true
				case 'r', 'R':
					opts.recursive = true
				case 'l':
					opts.filesWithMatches = true
				case 'c':
					opts.count = true
				case 'v':
					opts.invert = true
				case 'F':
					opts.fixed = true
				case 'E':
					opts.extended = true
				case 'H':
					opts.withFilename = true
				case 'h':
					opts.noFilename = true
				case 's':
					opts.suppressErrors = true
				default:
					return 0, false
				}
			}
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) == 0 {
		return 0, false
	}
	if (opts.withFilename && opts.noFilename) || (opts.filesWithMatches && opts.count) || (opts.fixed && opts.extended) {
		return 0, false
	}
	pattern := positional[0]
	paths := positional[1:]
	if opts.recursive && len(paths) == 0 {
		paths = []string{"."}
	}
	if len(paths) == 0 {
		return 0, false
	}

	expr := pattern
	switch {
	case opts.fixed:
		expr = regexp.QuoteMeta(pattern)
	case !opts.extended:
		translated, ok := breToRE2(pattern)
		if !ok {
			return 0, false
		}
		expr = translated
	}
	if opts.ignoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return 0, false
	}

	defaultShowName := opts.recursive || len(paths) > 1
	if opts.noFilename {
		defaultShowName = false
	}
	if opts.withFilename {
		defaultShowName = true
	}

	anyMatch := false
	hadError := false

	processFile := func(displayName string, data []byte) {
		showName := defaultShowName
		if opts.filesWithMatches {
			showName = true
		}
		lines := splitFileLines(data)
		matched := 0
		for idx, line := range lines {
			ok := re.MatchString(line)
			if opts.invert {
				ok = !ok
			}
			if !ok {
				continue
			}
			matched++
			if opts.filesWithMatches || opts.count {
				continue
			}
			var b strings.Builder
			if showName {
				b.WriteString(displayName)
				b.WriteByte(':')
			}
			if opts.lineNumber {
				b.WriteString(strconv.Itoa(idx + 1))
				b.WriteByte(':')
			}
			b.WriteString(line)
			b.WriteByte('\n')
			io.WriteString(fc.out, b.String())
		}
		if matched > 0 {
			anyMatch = true
		}
		if opts.filesWithMatches {
			if matched > 0 {
				fmt.Fprintln(fc.out, displayName)
			}
			return
		}
		if opts.count {
			if showName {
				fmt.Fprintf(fc.out, "%s:%d\n", displayName, matched)
			} else {
				fmt.Fprintf(fc.out, "%d\n", matched)
			}
		}
	}

	readAndProcess := func(name, displayName string) {
		path := fc.resolve(name)
		data, err := os.ReadFile(path)
		if err != nil {
			if !opts.suppressErrors {
				fmt.Fprintf(fc.err, "grep: %s: %s\n", displayName, errnoMessage(err))
			}
			hadError = true
			return
		}
		processFile(displayName, data)
	}

	for _, name := range paths {
		path := fc.resolve(name)
		info, err := os.Stat(path)
		if err != nil {
			if !opts.suppressErrors {
				fmt.Fprintf(fc.err, "grep: %s: %s\n", name, errnoMessage(err))
			}
			hadError = true
			continue
		}
		if !opts.recursive {
			if info.IsDir() {
				if !opts.suppressErrors {
					fmt.Fprintf(fc.err, "grep: %s: Is a directory\n", name)
				}
				hadError = true
				continue
			}
			readAndProcess(name, name)
			continue
		}
		if !info.IsDir() {
			readAndProcess(name, name)
			continue
		}
		walkErr := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			rel, relErr := filepath.Rel(path, p)
			if relErr != nil {
				rel = "."
			}
			display := joinFindDisplay(name, rel)
			if err != nil {
				if !opts.suppressErrors {
					fmt.Fprintf(fc.err, "grep: %s: %s\n", display, errnoMessage(err))
				}
				hadError = true
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				if !opts.suppressErrors {
					fmt.Fprintf(fc.err, "grep: %s: %s\n", display, errnoMessage(rerr))
				}
				hadError = true
				return nil
			}
			processFile(display, data)
			return nil
		})
		if walkErr != nil {
			hadError = true
		}
	}

	switch {
	case hadError:
		return 2, true
	case anyMatch:
		return 0, true
	default:
		return 1, true
	}
}

func splitFileLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	if data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	parts := bytes.Split(data, []byte{'\n'})
	lines := make([]string, len(parts))
	for i, part := range parts {
		lines[i] = string(part)
	}
	return lines
}

// breToRE2 translates a POSIX basic regular expression into an RE2 pattern for
// the common subset, escaping ERE-only metacharacters that BRE treats as
// literal. It reports ok=false for BRE-only escapes such as \( or \{ so the
// caller can fall back to the shell.
func breToRE2(pattern string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '\\':
			if i+1 >= len(pattern) {
				return "", false
			}
			next := pattern[i+1]
			switch next {
			case '(', ')', '{', '}', '+', '?', '|':
				return "", false
			}
			b.WriteByte('\\')
			b.WriteByte(next)
			i++
		case '[':
			end, ok := copyBracket(&b, pattern[i:])
			if !ok {
				return "", false
			}
			i += end - 1
		case '+', '?', '|', '(', ')', '{', '}':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

func copyBracket(b *strings.Builder, s string) (int, bool) {
	// s starts with '['. Copy through the matching ']' (handling leading
	// negation, literal ']' first, and backslash escapes).
	i := 1
	if i < len(s) && s[i] == '^' {
		i++
	}
	if i < len(s) && s[i] == ']' {
		i++
	}
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == '[' && i+1 < len(s) && s[i+1] == ':' {
			// POSIX class like [:alpha:]
			if end := strings.Index(s[i+2:], ":]"); end >= 0 {
				i += 2 + end + 2
				continue
			}
		}
		if s[i] == ']' {
			b.WriteString(s[:i+1])
			return i + 1, true
		}
		i++
	}
	return 0, false
}

// ---- find ----

type findExpr struct {
	hasName  bool
	name     string
	iname    bool
	hasType  bool
	typ      string
	hasMax   bool
	maxDepth int
	hasMin   bool
	minDepth int
}

func fastFind(fc *fastCtx, args []string) (int, bool) {
	var roots []string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "" || strings.HasPrefix(a, "-") || a == "!" || a == "(" || a == ")" {
			break
		}
		roots = append(roots, a)
		i++
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	var expr findExpr
	for i < len(args) {
		switch args[i] {
		case "-name", "-iname":
			if expr.hasName || i+1 >= len(args) {
				return 0, false
			}
			if _, err := filepath.Match(args[i+1], ""); err != nil {
				return 0, false
			}
			expr.hasName = true
			expr.name = args[i+1]
			expr.iname = args[i] == "-iname"
			i += 2
		case "-type":
			if expr.hasType || i+1 >= len(args) {
				return 0, false
			}
			t := args[i+1]
			if t != "f" && t != "d" && t != "l" {
				return 0, false
			}
			expr.hasType = true
			expr.typ = t
			i += 2
		case "-maxdepth", "-mindepth":
			if i+1 >= len(args) {
				return 0, false
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				return 0, false
			}
			if args[i] == "-maxdepth" {
				if expr.hasMax {
					return 0, false
				}
				expr.hasMax, expr.maxDepth = true, n
			} else {
				if expr.hasMin {
					return 0, false
				}
				expr.hasMin, expr.minDepth = true, n
			}
			i += 2
		case "-print":
			i++
		default:
			return 0, false
		}
	}

	exit := 0
	for _, root := range roots {
		rootPath := fc.resolve(root)
		walkErr := filepath.WalkDir(rootPath, func(p string, d fs.DirEntry, werr error) error {
			rel, relErr := filepath.Rel(rootPath, p)
			if relErr != nil {
				rel = "."
			}
			depth := 0
			if rel != "." {
				depth = strings.Count(rel, string(filepath.Separator)) + 1
			}
			display := joinFindDisplay(root, rel)
			if werr != nil {
				fmt.Fprintf(fc.err, "find: %s: %s\n", display, errnoMessage(werr))
				exit = 1
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if expr.hasMax && depth > expr.maxDepth {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			print := true
			if expr.hasMin && depth < expr.minDepth {
				print = false
			}
			if print && expr.hasName {
				name := d.Name()
				pat := expr.name
				if expr.iname {
					name = strings.ToLower(name)
					pat = strings.ToLower(pat)
				}
				matched, _ := filepath.Match(pat, name)
				if !matched {
					print = false
				}
			}
			if print && expr.hasType {
				switch expr.typ {
				case "f":
					if !d.Type().IsRegular() {
						print = false
					}
				case "d":
					if !d.IsDir() {
						print = false
					}
				case "l":
					if d.Type()&fs.ModeSymlink == 0 {
						print = false
					}
				}
			}
			if print {
				fmt.Fprintln(fc.out, display)
			}
			if d.IsDir() && expr.hasMax && depth >= expr.maxDepth {
				return fs.SkipDir
			}
			return nil
		})
		if walkErr != nil {
			fmt.Fprintf(fc.err, "find: %s: %s\n", root, errnoMessage(walkErr))
			exit = 1
		}
	}
	return exit, true
}

func joinFindDisplay(root, rel string) string {
	if rel == "." || rel == "" {
		return root
	}
	if root == "/" {
		return "/" + rel
	}
	if strings.HasSuffix(root, "/") {
		return root + rel
	}
	return root + "/" + strings.TrimPrefix(filepath.ToSlash(rel), "./")
}

// ---- wc ----

func fastWC(fc *fastCtx, args []string) (int, bool) {
	showLines, showWords, showBytes := false, false, false
	var files []string
	parsing := true
	for _, arg := range args {
		if parsing && arg == "--" {
			parsing = false
			continue
		}
		if parsing && strings.HasPrefix(arg, "-") && arg != "-" {
			for _, ch := range arg[1:] {
				switch ch {
				case 'l':
					showLines = true
				case 'w':
					showWords = true
				case 'c':
					showBytes = true
				default:
					return 0, false
				}
			}
			continue
		}
		if arg == "-" || arg == "" {
			return 0, false
		}
		files = append(files, arg)
	}
	if len(files) == 0 {
		return 0, false
	}
	if !showLines && !showWords && !showBytes {
		showLines, showWords, showBytes = true, true, true
	}
	var totalLines, totalWords, totalBytes int64
	writeCounts := func(lines, words, bytes int64, name string, withName bool) {
		var b strings.Builder
		if showLines {
			fmt.Fprintf(&b, "%8d", lines)
		}
		if showWords {
			fmt.Fprintf(&b, "%8d", words)
		}
		if showBytes {
			fmt.Fprintf(&b, "%8d", bytes)
		}
		if withName {
			b.WriteByte(' ')
			b.WriteString(name)
		}
		b.WriteByte('\n')
		io.WriteString(fc.out, b.String())
	}
	exit := 0
	for _, name := range files {
		path := fc.resolve(name)
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			fmt.Fprintf(fc.err, "wc: %s: Is a directory\n", name)
			exit = 1
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(fc.err, "wc: %s: %s\n", name, errnoMessage(err))
			exit = 1
			continue
		}
		lines := int64(bytes.Count(data, []byte{'\n'}))
		words := int64(len(strings.Fields(string(data))))
		byteCount := int64(len(data))
		totalLines += lines
		totalWords += words
		totalBytes += byteCount
		writeCounts(lines, words, byteCount, name, true)
	}
	if len(files) > 1 {
		writeCounts(totalLines, totalWords, totalBytes, "total", true)
	}
	return exit, true
}

// ---- head ----

func fastHead(fc *fastCtx, args []string) (int, bool) {
	mode := byte('l')
	count := 10
	var files []string
	parsing := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if parsing && arg == "--" {
			parsing = false
			continue
		}
		if parsing && strings.HasPrefix(arg, "-") && arg != "-" {
			switch {
			case arg == "-n" || arg == "-c":
				if i+1 >= len(args) {
					return 0, false
				}
				n, err := strconv.Atoi(args[i+1])
				if err != nil || n < 0 {
					return 0, false
				}
				mode, count = arg[1], n
				i++
			case strings.HasPrefix(arg, "-n") && len(arg) > 2:
				n, err := strconv.Atoi(arg[2:])
				if err != nil || n < 0 {
					return 0, false
				}
				mode, count = 'l', n
			case strings.HasPrefix(arg, "-c") && len(arg) > 2:
				n, err := strconv.Atoi(arg[2:])
				if err != nil || n < 0 {
					return 0, false
				}
				mode, count = 'c', n
			case len(arg) > 1 && arg[1] >= '0' && arg[1] <= '9':
				n, err := strconv.Atoi(arg[1:])
				if err != nil || n < 0 {
					return 0, false
				}
				mode, count = 'l', n
			default:
				return 0, false
			}
			continue
		}
		if arg == "-" || arg == "" {
			return 0, false
		}
		files = append(files, arg)
	}
	if len(files) == 0 {
		return 0, false
	}
	exit := 0
	multiple := len(files) > 1
	for idx, name := range files {
		path := fc.resolve(name)
		info, err := os.Stat(path)
		if err != nil {
			fmt.Fprintf(fc.err, "head: %s: %s\n", name, errnoMessage(err))
			exit = 1
			continue
		}
		if info.IsDir() {
			fmt.Fprintf(fc.err, "head: %s: Is a directory\n", name)
			exit = 1
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(fc.err, "head: %s: %s\n", name, errnoMessage(err))
			exit = 1
			continue
		}
		if multiple {
			if idx > 0 {
				fmt.Fprintln(fc.out)
			}
			fmt.Fprintf(fc.out, "==> %s <==\n", name)
		}
		if mode == 'c' {
			if count > 0 {
				if _, err := io.CopyN(fc.out, f, int64(count)); err != nil && err != io.EOF {
					fmt.Fprintf(fc.err, "head: %s: %s\n", name, errnoMessage(err))
					exit = 1
				}
			}
		} else if count > 0 {
			r := bufio.NewReader(f)
			for line := 0; line < count; line++ {
				text, rerr := r.ReadString('\n')
				if len(text) > 0 {
					io.WriteString(fc.out, text)
				}
				if rerr != nil {
					if rerr != io.EOF {
						fmt.Fprintf(fc.err, "head: %s: %s\n", name, errnoMessage(rerr))
						exit = 1
					}
					break
				}
			}
		}
		_ = f.Close()
	}
	return exit, true
}
