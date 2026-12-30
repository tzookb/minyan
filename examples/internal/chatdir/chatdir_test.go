package chatdir

import (
	"path/filepath"
	"testing"
)

func TestDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	if got, want := Default(), filepath.Join(home, ".minyan", "chats"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
