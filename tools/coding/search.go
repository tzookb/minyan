package coding

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tzookb/minyan"
)

// GrepDetails is attached to grep results.
type GrepDetails struct {
	MatchLimitReached int         `json:"matchLimitReached,omitempty"`
	Truncation        *Truncation `json:"truncation,omitempty"`
	LinesTruncated    bool        `json:"linesTruncated,omitempty"`
}

// Grep searches file contents. It uses ripgrep when installed and falls back to a Go walker that
// also skips node_modules. Both leave out what .gitignore and .ignore files exclude.
func Grep(cwd string) minyan.Tool {
	const defaultLimit = 100
	return minyan.Tool{
		Name:  "grep",
		Label: "grep",
		Description: fmt.Sprintf("Search file contents for a pattern. Returns matching lines with file paths and line numbers. Respects .gitignore. Output is truncated to %d matches or %dKB (whichever is hit first). Long lines are truncated to %d chars.",
			defaultLimit, DefaultMaxBytes/1024, GrepMaxLineLength),
		PromptSnippet: "Search file contents for patterns (respects .gitignore)",
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"pattern":{"type":"string","description":"Search pattern (regex or literal string)"},
			"path":{"type":"string","description":"Directory or file to search (default: current directory)"},
			"glob":{"type":"string","description":"Filter files by glob pattern relative to path, e.g. 'src/**/*.ts'. Without '/', e.g. '*.ts', it matches file names at any depth"},
			"ignoreCase":{"type":"boolean","description":"Case-insensitive search (default: false)"},
			"literal":{"type":"boolean","description":"Treat pattern as literal string instead of regex (default: false)"},
			"context":{"type":"number","description":"Number of lines to show before and after each match (default: 0)"},
			"limit":{"type":"number","description":"Maximum number of matches to return (default: 100)"}},
			"required":["pattern"]}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			a, err := decode[struct {
				Pattern    string   `json:"pattern"`
				Path       string   `json:"path"`
				Glob       string   `json:"glob"`
				IgnoreCase bool     `json:"ignoreCase"`
				Literal    bool     `json:"literal"`
				Context    *float64 `json:"context"`
				Limit      *float64 `json:"limit"`
			}](raw)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			searchPath := cwd
			if a.Path != "" {
				searchPath = ResolvePath(a.Path, cwd)
			}
			st, err := os.Stat(searchPath)
			if err != nil {
				return minyan.ToolResult{}, fmt.Errorf("Path not found: %s", searchPath)
			}
			limit := defaultLimit
			if a.Limit != nil && *a.Limit > 0 {
				limit = int(*a.Limit)
			}
			ctxLines := 0
			if a.Context != nil && *a.Context > 0 {
				ctxLines = int(math.Min(*a.Context, 1000))
			}
			g := &grepCollector{limit: limit, ctxLines: ctxLines}
			root := searchPath
			if !st.IsDir() {
				root = filepath.Dir(searchPath)
			}
			g.rel = func(p string) string {
				if !filepath.IsAbs(p) {
					p = filepath.Join(root, p)
				}
				if !st.IsDir() {
					return filepath.Base(p)
				}
				r, err := filepath.Rel(searchPath, p)
				if err != nil {
					return p
				}
				return filepath.ToSlash(r)
			}

			if rg, err := exec.LookPath("rg"); err == nil {
				err = grepRipgrep(ctx, rg, searchPath, st.IsDir(), a.Pattern, a.Glob, a.IgnoreCase, a.Literal, ctxLines, g)
				if err != nil {
					return minyan.ToolResult{}, err
				}
			} else if err := grepWalk(ctx, searchPath, st.IsDir(), a.Pattern, a.Glob, a.IgnoreCase, a.Literal, ctxLines, g); err != nil {
				return minyan.ToolResult{}, err
			}
			if ctx.Err() != nil {
				return minyan.ToolResult{}, errors.New("Operation aborted")
			}
			return g.result(), nil
		},
	}
}

// grepCollector applies the match limit rules: after the limit-th match, keep that match's trailing
// context and stop at the next match.
type grepCollector struct {
	limit, ctxLines   int
	rel               func(string) string
	lines             []string
	bytes, count      int
	matches           int
	limitHit, reached bool
	done              bool
	lastFile          string
	trailingEnd       int
	linesTruncated    bool
}

func (g *grepCollector) push(file string, line int, txt string, isMatch bool) {
	g.lastFile = file
	txt = strings.TrimRight(txt, "\r\n")
	t, cut := TruncateLine(txt, GrepMaxLineLength)
	if cut {
		g.linesTruncated = true
	}
	var s string
	if isMatch {
		s = fmt.Sprintf("%s:%d: %s", g.rel(file), line, t)
	} else {
		s = fmt.Sprintf("%s-%d- %s", g.rel(file), line, t)
	}
	if g.bytes-1 <= DefaultMaxBytes {
		g.lines = append(g.lines, s)
	}
	g.bytes += len(s) + 1
	g.count++
}

// add returns false when collection should stop.
func (g *grepCollector) add(file string, line int, txt string, isMatch bool) bool {
	if g.done {
		return false
	}
	if !g.limitHit {
		g.push(file, line, txt, isMatch)
		if isMatch {
			g.matches++
			if g.matches >= g.limit {
				g.limitHit = true
				g.trailingEnd = line + g.ctxLines
			}
		}
		return true
	}
	inWindow := file == g.lastFile && line <= g.trailingEnd
	if inWindow {
		g.push(file, line, txt, false)
	}
	if isMatch {
		g.reached = true
	}
	if g.reached && !(inWindow && line < g.trailingEnd) {
		g.done = true
		return false
	}
	return true
}

func (g *grepCollector) result() minyan.ToolResult {
	if g.matches == 0 {
		return text("No matches found", nil)
	}
	out, t := TruncateHead(strings.Join(g.lines, "\n"), math.MaxInt32, DefaultMaxBytes)
	var d GrepDetails
	var notices []string
	if g.reached {
		notices = append(notices, fmt.Sprintf("%d matches limit reached. Use limit=%d for more, or refine pattern", g.limit, g.limit*2))
		d.MatchLimitReached = g.limit
	}
	if t.Truncated {
		notices = append(notices, FormatSize(DefaultMaxBytes)+" limit reached")
		d.Truncation = &t
	}
	if g.linesTruncated {
		notices = append(notices, fmt.Sprintf("Some lines truncated to %d chars. Use read tool to see full lines", GrepMaxLineLength))
		d.LinesTruncated = true
	}
	if len(notices) > 0 {
		out += "\n\n[" + strings.Join(notices, ". ") + "]"
		return text(out, d)
	}
	return text(out, nil)
}

type rgText struct {
	Text  *string `json:"text"`
	Bytes *string `json:"bytes"`
}

func (t rgText) String() string {
	if t.Text != nil {
		return *t.Text
	}
	if t.Bytes != nil {
		if b, err := base64.StdEncoding.DecodeString(*t.Bytes); err == nil {
			return string(b)
		}
	}
	return ""
}

func grepRipgrep(ctx context.Context, rg, searchPath string, isDir bool, pattern, glob string, ignoreCase, literal bool, ctxLines int, g *grepCollector) error {
	args := []string{"--no-config", "--json", "--line-number", "--color=never", "--hidden", "--glob", "!.git"}
	if ignoreCase {
		args = append(args, "--ignore-case")
	}
	if literal {
		args = append(args, "--fixed-strings")
	}
	keep := func(string) bool { return true }
	if isDir {
		var globArgs []string
		globArgs, keep = rgGlob(glob)
		args = append(args, globArgs...)
	}
	if ctxLines > 0 {
		args = append(args, "--context", fmt.Sprint(ctxLines))
	}
	target := searchPath
	if isDir {
		target = "."
	}
	args = append(args, "--", pattern, target)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, rg, args...)
	if isDir {
		cmd.Dir = searchPath
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Failed to run ripgrep: %w", err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	stopped := false
	for sc.Scan() {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Path       rgText `json:"path"`
				Lines      rgText `json:"lines"`
				LineNumber *int   `json:"line_number"`
			} `json:"data"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil || (ev.Type != "match" && ev.Type != "context") || ev.Data.LineNumber == nil {
			continue
		}
		if !keep(g.rel(ev.Data.Path.String())) {
			continue
		}
		if !g.add(ev.Data.Path.String(), *ev.Data.LineNumber, ev.Data.Lines.String(), ev.Type == "match") {
			stopped = true
			cancel()
			break
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return errors.New("Operation aborted")
	}
	if stopped {
		return nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() != 1 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = fmt.Sprintf("ripgrep exited with code %d", ee.ExitCode())
		}
		return errors.New(msg)
	}
	return nil
}

func grepWalk(ctx context.Context, searchPath string, isDir bool, pattern, glob string, ignoreCase, literal bool, ctxLines int, g *grepCollector) error {
	if literal {
		pattern = regexp.QuoteMeta(pattern)
	}
	if ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("regex parse error: %v", err)
	}
	keep := globFilter(glob)
	files, err := walkFiles(ctx, searchPath, isDir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if isDir && !keep(g.rel(f)) {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil || isBinary(data) {
			continue
		}
		lines := strings.Split(string(data), "\n")
		last := -1 // last emitted line index, to avoid duplicate context lines
		for i, l := range lines {
			if !re.MatchString(l) {
				continue
			}
			for c := max(last+1, i-ctxLines); c < i; c++ {
				if !g.add(f, c+1, lines[c], false) {
					return nil
				}
			}
			if !g.add(f, i+1, l, true) {
				return nil
			}
			last = i
			for c := i + 1; c <= i+ctxLines && c < len(lines); c++ {
				if re.MatchString(lines[c]) {
					break
				}
				if !g.add(f, c+1, lines[c], false) {
					return nil
				}
				last = c
			}
		}
	}
	return nil
}

func isBinary(b []byte) bool {
	n := min(len(b), 8000)
	for _, c := range b[:n] {
		if c == 0 {
			return true
		}
	}
	return false
}

var skipNames = map[string]bool{".git": true, "node_modules": true}

func walkFiles(ctx context.Context, root string, isDir bool) ([]string, error) {
	if !isDir {
		return []string{root}, nil
	}
	var out []string
	var walk func(dir string, ig ignores) error
	walk = func(dir string, ig ignores) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		entries, _ := os.ReadDir(dir) // a directory that can't be read is left out
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if skipNames[e.Name()] || ig.match(p, e.IsDir()) {
				continue
			}
			if !e.IsDir() {
				out = append(out, p)
			} else if err := walk(p, ig.enter(p)); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(root, ignoresAt(root))
	sort.Strings(out)
	return out, err
}

// globFilter reports which paths, relative to the search directory, a glob of the model selects.
// A leading "!" selects all others.
func globFilter(glob string) func(rel string) bool {
	glob, not := strings.CutPrefix(glob, "!")
	glob = strings.TrimPrefix(glob, "./")
	if glob == "" {
		return func(string) bool { return true }
	}
	re := globRegexp(strings.TrimPrefix(glob, "/"))
	return func(rel string) bool { return matchGlob(re, glob, rel) != not }
}

// rgGlob is globFilter for ripgrep, whose --glob can't be used: it brings back ignored files, even
// those in .git. A glob for file names becomes a file type, which doesn't, so that ripgrep need not
// search the other files. The results still have to pass the filter.
func rgGlob(glob string) (args []string, keep func(rel string) bool) {
	if name := strings.TrimPrefix(glob, "./"); name != "" && !strings.ContainsAny(name, "/:!") {
		args = []string{"--type-add", "wanted:" + name, "--type", "wanted"}
	}
	return args, globFilter(glob)
}

// globRegexp converts a gitignore-style glob (**, *, ?, {a,b}, [..]) to a regexp.
func globRegexp(glob string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	braces := 0
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '\\':
			i++
			if i < len(glob) {
				b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
			}
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			braces++
			b.WriteString("(?:")
		case '}':
			if braces == 0 {
				b.WriteString(`\}`)
				continue
			}
			braces--
			b.WriteString(")")
		case ',':
			if braces == 0 {
				b.WriteString(",")
				continue
			}
			b.WriteString("|")
		case '[':
			j := strings.IndexByte(glob[i:], ']')
			if j > 0 {
				class := glob[i : i+j+1]
				if strings.HasPrefix(class, "[!") {
					class = "[^" + class[2:]
				}
				b.WriteString(class)
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile("^" + regexp.QuoteMeta(glob) + "$")
	}
	return re
}

// matchGlob: patterns without '/' match the file name at any depth.
func matchGlob(re *regexp.Regexp, glob, rel string) bool {
	if !strings.Contains(glob, "/") {
		return re.MatchString(filepath.Base(rel))
	}
	return re.MatchString(rel)
}

// Find finds files by glob (uses `rg --files` when available).
func Find(cwd string) minyan.Tool {
	const defaultLimit = 1000
	return minyan.Tool{
		Name:  "find",
		Label: "find",
		Description: fmt.Sprintf("Search for files by glob pattern. Returns matching file paths relative to the search directory. Respects .gitignore. Output is truncated to %d results or %dKB (whichever is hit first).",
			defaultLimit, DefaultMaxBytes/1024),
		PromptSnippet: "Find files by glob pattern (respects .gitignore)",
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"pattern":{"type":"string","description":"Glob pattern relative to the search directory, e.g. 'src/**/*.ts'. Without '/', e.g. '*.ts', it matches file names at any depth"},
			"path":{"type":"string","description":"Directory to search in (default: current directory)"},
			"limit":{"type":"number","description":"Maximum number of results (default: 1000)"}},
			"required":["pattern"]}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			a, err := decode[struct {
				Pattern string   `json:"pattern"`
				Path    string   `json:"path"`
				Limit   *float64 `json:"limit"`
			}](raw)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			dir := cwd
			if a.Path != "" {
				dir = ResolvePath(a.Path, cwd)
			}
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				return minyan.ToolResult{}, fmt.Errorf("Path not found: %s", dir)
			}
			limit := defaultLimit
			if a.Limit != nil && *a.Limit > 0 {
				limit = int(*a.Limit)
			}
			var rels []string
			if rg, err := exec.LookPath("rg"); err == nil {
				args, keep := rgGlob(a.Pattern)
				cmd := exec.CommandContext(ctx, rg, append([]string{"--no-config", "--files", "--hidden", "--glob", "!.git"}, args...)...)
				cmd.Dir = dir
				out, err := cmd.Output()
				var ee *exec.ExitError
				if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
					return minyan.ToolResult{}, fmt.Errorf("find failed: %v", err)
				}
				for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
					if l = filepath.ToSlash(strings.TrimPrefix(l, "./")); l != "" && keep(l) {
						rels = append(rels, l)
					}
				}
			} else {
				files, err := walkFiles(ctx, dir, true)
				if err != nil {
					return minyan.ToolResult{}, err
				}
				keep := globFilter(a.Pattern)
				for _, f := range files {
					r, _ := filepath.Rel(dir, f)
					r = filepath.ToSlash(r)
					if keep(r) {
						rels = append(rels, r)
					}
				}
			}
			if ctx.Err() != nil {
				return minyan.ToolResult{}, errors.New("Operation aborted")
			}
			if len(rels) == 0 {
				return text("No files found matching pattern", nil), nil
			}
			sort.Strings(rels)
			limited := len(rels) > limit
			if limited {
				rels = rels[:limit]
			}
			out, t := TruncateHead(strings.Join(rels, "\n"), math.MaxInt32, DefaultMaxBytes)
			var notices []string
			if limited {
				notices = append(notices, fmt.Sprintf("%d results limit reached. Use limit=%d for more, or refine pattern", limit, limit*2))
			}
			if t.Truncated {
				notices = append(notices, FormatSize(DefaultMaxBytes)+" limit reached")
			}
			if len(notices) > 0 {
				out += "\n\n[" + strings.Join(notices, ". ") + "]"
			}
			return text(out, nil), nil
		},
	}
}

// Core returns read, bash, edit and write.
func Core(cwd string) []minyan.Tool {
	return []minyan.Tool{Read(cwd), Bash(cwd, BashOptions{}), EditTool(cwd), Write(cwd)}
}

// All returns every tool in this package.
func All(cwd string) []minyan.Tool {
	return append(Core(cwd), Grep(cwd), Find(cwd), Ls(cwd))
}
