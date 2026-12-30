package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tzookb/minyan"
)

// maxImageBytes is the largest image Anthropic takes: 5 MB, counted in base64. A larger one would
// make the provider refuse this request and every later one.
const maxImageBytes = 5 << 20 / 4 * 3

// imageType goes by the bytes, not the name. It is "" for anything models don't take as an image.
func imageType(b []byte) string {
	switch kind := http.DetectContentType(b); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return kind
	}
	return ""
}

// ReadDetails is attached to read results.
type ReadDetails struct {
	Truncation *Truncation `json:"truncation,omitempty"`
}

// Read reads a file, with line offsets and truncation. An image is returned as an image, which the
// model sees when LoopConfig.ToolResultFiles is set.
func Read(cwd string) minyan.Tool {
	return minyan.Tool{
		Name:  "read",
		Label: "read",
		Description: fmt.Sprintf("Read the contents of a file. Supports text files and images (png, jpg, gif, webp). For text files, output is truncated to %d lines or %dKB (whichever is hit first). Use offset/limit for large files. When you need the full file, continue with offset until complete.",
			DefaultMaxLines, DefaultMaxBytes/1024),
		PromptSnippet:    "Read file contents",
		PromptGuidelines: []string{"Use read to examine files instead of cat or sed."},
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"path":{"type":"string","description":"Path to the file to read (relative or absolute)"},
			"offset":{"type":"number","description":"Line number to start reading from (1-indexed)"},
			"limit":{"type":"number","description":"Maximum number of lines to read"}},
			"required":["path"]}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			a, err := decode[struct {
				Path   string   `json:"path"`
				Offset *float64 `json:"offset"`
				Limit  *float64 `json:"limit"`
			}](raw)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			if ctx.Err() != nil {
				return minyan.ToolResult{}, fmt.Errorf("Operation aborted")
			}
			abs := resolveReadPath(a.Path, cwd)
			data, err := os.ReadFile(abs)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			if kind := imageType(data); kind != "" {
				if len(data) > maxImageBytes {
					return minyan.ToolResult{}, fmt.Errorf("The image is too large to open: %s, the limit is %s. Make a smaller copy first", FormatSize(len(data)), FormatSize(maxImageBytes))
				}
				r := text(fmt.Sprintf("Read image file [%s] (%s)", kind, FormatSize(len(data))), nil)
				r.Content = append(r.Content, minyan.Image(kind, data))
				return r, nil
			}
			if strings.EqualFold(filepath.Ext(abs), ".bmp") {
				return minyan.ToolResult{}, fmt.Errorf("BMP images can't be opened. Convert it to PNG first")
			}
			content := strings.TrimPrefix(string(data), "\ufeff")
			all := strings.Split(content, "\n")
			total := len(all)

			start := 0
			if a.Offset != nil && *a.Offset > 0 {
				start = int(math.Max(0, *a.Offset-1))
			}
			if start >= total {
				return minyan.ToolResult{}, fmt.Errorf("Offset %v is beyond end of file (%d lines total)", *a.Offset, total)
			}
			end := total
			var userLimited *int
			if a.Limit != nil && *a.Limit >= 0 {
				n := int(*a.Limit)
				if start+n < total {
					end = start + n
				}
				m := end - start
				userLimited = &m
			}
			selected := strings.Join(all[start:end], "\n")
			out, t := TruncateHead(selected, DefaultMaxLines, DefaultMaxBytes)
			startDisplay := start + 1
			switch {
			case t.FirstLineTooBig:
				out = fmt.Sprintf("[Line %d is %s, exceeds %s limit. Use bash: sed -n '%dp' %s | head -c %d]",
					startDisplay, FormatSize(len(all[start])), FormatSize(DefaultMaxBytes), startDisplay, a.Path, DefaultMaxBytes)
				return text(out, ReadDetails{Truncation: &t}), nil
			case t.Truncated:
				endDisplay := startDisplay + t.OutputLines - 1
				if t.TruncatedBy == "lines" {
					out += fmt.Sprintf("\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", startDisplay, endDisplay, total, endDisplay+1)
				} else {
					out += fmt.Sprintf("\n\n[Showing lines %d-%d of %d (%s limit). Use offset=%d to continue.]", startDisplay, endDisplay, total, FormatSize(DefaultMaxBytes), endDisplay+1)
				}
				return text(out, ReadDetails{Truncation: &t}), nil
			case userLimited != nil && start+*userLimited < total:
				remaining := total - (start + *userLimited)
				out += fmt.Sprintf("\n\n[%d more lines in file. Use offset=%d to continue.]", remaining, start+*userLimited+1)
			}
			return text(out, nil), nil
		},
	}
}

// Write creates or overwrites a file.
func Write(cwd string) minyan.Tool {
	return minyan.Tool{
		Name:             "write",
		Label:            "write",
		Description:      "Write content to a file. Creates the file if it doesn't exist, overwrites if it does. Automatically creates parent directories.",
		PromptSnippet:    "Create or overwrite files",
		PromptGuidelines: []string{"Use write only for new files or complete rewrites."},
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"path":{"type":"string","description":"Path to the file to write (relative or absolute)"},
			"content":{"type":"string","description":"Content to write to the file"}},
			"required":["path","content"]}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			a, err := decode[struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}](raw)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			abs := ResolvePath(a.Path, cwd)
			return withFileLock(abs, func() (minyan.ToolResult, error) {
				if ctx.Err() != nil {
					return minyan.ToolResult{}, fmt.Errorf("Operation aborted")
				}
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					return minyan.ToolResult{}, err
				}
				if err := os.WriteFile(abs, []byte(a.Content), 0o644); err != nil {
					return minyan.ToolResult{}, err
				}
				return text(fmt.Sprintf("Successfully wrote %d bytes to %s", len(a.Content), a.Path), nil), nil
			})
		},
	}
}

// Ls lists a directory.
func Ls(cwd string) minyan.Tool {
	const defaultLimit = 500
	return minyan.Tool{
		Name:  "ls",
		Label: "ls",
		Description: fmt.Sprintf("List directory contents. Returns entries sorted alphabetically, with '/' suffix for directories. Includes dotfiles. Output is truncated to %d entries or %dKB (whichever is hit first).",
			defaultLimit, DefaultMaxBytes/1024),
		PromptSnippet: "List directory contents",
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"path":{"type":"string","description":"Directory to list (default: current directory)"},
			"limit":{"type":"number","description":"Maximum number of entries to return (default: 500)"}}}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			a, err := decode[struct {
				Path  string   `json:"path"`
				Limit *float64 `json:"limit"`
			}](raw)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			dir := cwd
			if a.Path != "" {
				dir = ResolvePath(a.Path, cwd)
			}
			limit := defaultLimit
			if a.Limit != nil && *a.Limit > 0 {
				limit = int(*a.Limit)
			}
			st, err := os.Stat(dir)
			if err != nil {
				return minyan.ToolResult{}, fmt.Errorf("Path not found: %s", dir)
			}
			if !st.IsDir() {
				return minyan.ToolResult{}, fmt.Errorf("Not a directory: %s", dir)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return minyan.ToolResult{}, err
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				n := e.Name()
				isDir := e.IsDir()
				if e.Type()&os.ModeSymlink != 0 {
					if s, err := os.Stat(filepath.Join(dir, n)); err == nil && s.IsDir() {
						isDir = true
					}
				}
				if isDir {
					n += "/"
				}
				names = append(names, n)
			}
			sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
			if len(names) == 0 {
				return text("(empty directory)", nil), nil
			}
			limited := false
			if len(names) > limit {
				names, limited = names[:limit], true
			}
			out, t := TruncateHead(strings.Join(names, "\n"), math.MaxInt32, DefaultMaxBytes)
			var notices []string
			if limited {
				notices = append(notices, fmt.Sprintf("%d entries limit reached. Use limit=%d for more", limit, limit*2))
			}
			if t.Truncated {
				notices = append(notices, fmt.Sprintf("%s limit reached", FormatSize(DefaultMaxBytes)))
			}
			if len(notices) > 0 {
				out += "\n\n[" + strings.Join(notices, ". ") + "]"
			}
			return text(out, nil), nil
		},
	}
}
