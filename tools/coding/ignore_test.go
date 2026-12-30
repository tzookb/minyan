package coding

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Both ways of searching must find the same files.
func TestIgnoreFiles(t *testing.T) {
	top := t.TempDir()
	write := func(name, s string) {
		p := filepath.Join(top, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "*.txt\n") // above the repository: does not count
	write("repo/.git/HEAD", "ref: refs/heads/main\n")
	write("repo/.git/info/exclude", "private.txt\n")
	write("repo/.gitignore", "# comment\n\nbuild/\n*.log\n!keep.log\n/root.txt\ndocs/*.tmp\na/**/z.txt\nall/**\nspaced.txt  \r\n\\#hash.txt\n[!a-y]1.txt\n")
	write("repo/.ignore", "vendor/\n!wanted.log\n")
	write("repo/sub/.gitignore", "!sub.log\nlocal.txt\n")
	write("repo/nested/.git/HEAD", "ref: refs/heads/main\n")
	for _, f := range strings.Fields(`build/out.txt sub/build/out.txt x.log keep.log wanted.log root.txt sub/root.txt
		docs/a.tmp docs/deep/a.tmp a/z.txt a/b/c/z.txt all/in.txt spaced.txt #hash.txt z1.txt b1.txt
		vendor/v.txt sub/sub.log sub/x.log sub/local.txt local.txt private.txt nested/x.log [id].txt plain.txt`) {
		write("repo/"+f, "needle\n")
	}
	write("norepo/.gitignore", "*.txt\n")
	write("norepo/a.txt", "needle\n")
	repo := filepath.Join(top, "repo")

	const visible = "[id].txt b1.txt docs/deep/a.tmp keep.log local.txt nested/x.log plain.txt sub/root.txt sub/sub.log wanted.log"
	for _, mode := range []string{"rg", "walk"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "walk" {
				t.Setenv("PATH", "/nonexistent")
			} else if _, err := exec.LookPath("rg"); err != nil {
				t.Skip("rg not installed")
			}
			for _, tt := range []struct{ dir, glob, want string }{
				{repo, "", visible},
				{repo, "**", visible},
				{repo, "*", visible},
				{repo, "*.log", "keep.log nested/x.log sub/sub.log wanted.log"},
				{repo, "sub/**/*.log", "sub/sub.log"},
				{repo, "./sub/*.txt", "sub/root.txt"},
				{repo, "/*.log", "keep.log wanted.log"},
				{repo, `\\[id\\].txt`, "[id].txt"},
				{repo, "!*.txt", "docs/deep/a.tmp keep.log nested/x.log sub/sub.log wanted.log"},
				{filepath.Join(repo, "sub"), "*", "root.txt sub.log"}, // the rules above it count
				{filepath.Join(repo, "build"), "*", "out.txt"},        // asked for by name
				{filepath.Join(top, "norepo"), "*.txt", "a.txt"},
			} {
				out, _, err := call(t, Grep(tt.dir), `{"pattern":"needle","glob":"`+tt.glob+`"}`)
				var got []string
				for _, l := range strings.Split(out, "\n") {
					got = append(got, strings.TrimSuffix(l, ":1: needle"))
				}
				if s := sorted(got); err != nil || s != tt.want {
					t.Errorf("grep %q in %s: %v\n got %s\nwant %s", tt.glob, tt.dir, err, s, tt.want)
				}
				if tt.glob == "" {
					continue
				}
				out, _, err = call(t, Find(tt.dir), `{"pattern":"`+tt.glob+`"}`)
				got = nil
				for _, l := range strings.Split(out, "\n") {
					if !strings.HasSuffix(l, "ignore") { // the ignore files themselves
						got = append(got, l)
					}
				}
				if s := sorted(got); err != nil || s != tt.want {
					t.Errorf("find %q in %s: %v\n got %s\nwant %s", tt.glob, tt.dir, err, s, tt.want)
				}
			}
		})
	}
}

func sorted(names []string) string {
	slices.Sort(names)
	return strings.Join(names, " ")
}
