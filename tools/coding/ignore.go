package coding

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ignores are the ignore rules in force in one directory, for walking without ripgrep. They follow
// ripgrep: .rgignore wins over .ignore, which wins over .gitignore, and .gitignore only counts
// inside a git repository. The user's global git excludes are not read.
type ignores struct {
	rg, plain, git []ignoreRule
	inRepo         bool
}

type ignoreRule struct {
	dir      string   // where the rule was written
	segments []string // the pattern, split at "/"
	negated  bool     // "!pattern" brings files back
	dirOnly  bool     // "pattern/"
}

// ignoresAt collects the rules for root, also those of the directories above it.
func ignoresAt(root string) ignores {
	var dirs []string
	for d := root; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if d == filepath.Dir(d) {
			break
		}
	}
	var ig ignores
	for _, d := range slices.Backward(dirs) {
		ig = ig.enter(d)
	}
	return ig
}

// enter returns the rules for dir, given those of its parent.
func (ig ignores) enter(dir string) ignores {
	if git := filepath.Join(dir, ".git"); exists(git) {
		// A repository inside another one starts over.
		ig.inRepo, ig.git = true, readIgnore(nil, dir, filepath.Join(git, "info", "exclude"))
	}
	if ig.inRepo {
		ig.git = readIgnore(ig.git, dir, filepath.Join(dir, ".gitignore"))
	}
	ig.plain = readIgnore(ig.plain, dir, filepath.Join(dir, ".ignore"))
	ig.rg = readIgnore(ig.rg, dir, filepath.Join(dir, ".rgignore"))
	return ig
}

func (ig ignores) match(p string, isDir bool) bool {
	for _, rules := range [][]ignoreRule{ig.rg, ig.plain, ig.git} {
		for _, r := range slices.Backward(rules) { // the last match decides
			if r.match(p, isDir) {
				return !r.negated
			}
		}
	}
	return false
}

func (r ignoreRule) match(p string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	rel, err := filepath.Rel(r.dir, p)
	return err == nil && matchSegments(r.segments, strings.Split(filepath.ToSlash(rel), "/"))
}

// readIgnore returns rules followed by those in file, without changing rules: sibling directories
// share it.
func readIgnore(rules []ignoreRule, dir, file string) []ignoreRule {
	data, err := os.ReadFile(file)
	if err != nil {
		return rules
	}
	rules = slices.Clip(rules)
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = line[:len(line)-1]
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{dir: dir}
		line, r.negated = strings.CutPrefix(line, "!")
		line, r.dirOnly = strings.CutSuffix(line, "/")
		if line == "" {
			continue
		}
		if !strings.Contains(line, "/") {
			line = "**/" + line // a name matches at any depth
		}
		line = strings.ReplaceAll(strings.TrimPrefix(line, "/"), "[!", "[^")
		r.segments = strings.Split(line, "/")
		rules = append(rules, r)
	}
	return rules
}

// matchSegments matches a path. "**" stands for any number of directories, and at the end of the
// pattern for everything inside.
func matchSegments(pattern, name []string) bool {
	for i, seg := range pattern {
		if seg == "**" {
			rest := pattern[i+1:]
			if len(rest) == 0 {
				return len(name) > i
			}
			for j := i; j < len(name); j++ {
				if matchSegments(rest, name[j:]) {
					return true
				}
			}
			return false
		}
		if i >= len(name) {
			return false
		}
		if ok, _ := path.Match(seg, name[i]); !ok {
			return false
		}
	}
	return len(pattern) == len(name)
}
