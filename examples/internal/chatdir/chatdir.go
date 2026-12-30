// Package chatdir says where the chat examples save conversations. It is example code, not part of
// the framework.
package chatdir

import (
	"os"
	"path/filepath"
)

// Default is ~/.minyan/chats.
func Default() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".minyan", "chats")
}
