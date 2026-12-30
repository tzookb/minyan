package coding

import (
	"path/filepath"
	"regexp"
	"strings"
)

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
