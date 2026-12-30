package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// useShellPath takes PATH from the user's shell. An app started from the Dock or the Finder gets a short
// one, without the folders of Homebrew or Node, and then no MCP server started with npx is found.
func useShellPath() {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	const mark = "__minyan_path__"
	cmd := exec.CommandContext(ctx, shell, "-ilc", `printf '%s%s%s' `+mark+` "$PATH" `+mark)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	if parts := strings.Split(string(out), mark); len(parts) == 3 && strings.Contains(parts[1], "/") {
		_ = os.Setenv("PATH", parts[1])
	}
}
