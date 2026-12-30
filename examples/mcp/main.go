// Command mcp gives an agent the tools of an MCP server.
//
//	ANTHROPIC_API_KEY=... go run ./examples/mcp                                   # a public documentation server
//	ANTHROPIC_API_KEY=... go run ./examples/mcp -url https://example.com/mcp -q "..."
//	ANTHROPIC_API_KEY=... go run ./examples/mcp -q "What is in this folder?" npx -y @modelcontextprotocol/server-filesystem .
//	go run ./examples/mcp -list                                                   # only print the tools
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/mcp"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	url := flag.String("url", "https://mcp.deepwiki.com/mcp", "address of a remote server, used without a command")
	question := flag.String("q", "What is the modelcontextprotocol/go-sdk repo for? Answer in two sentences.", "what to ask")
	list := flag.Bool("list", false, "print the server's tools and stop")
	flag.Parse()

	server := mcp.Server{Name: "demo", URL: *url, Deferred: true}
	if flag.NArg() > 0 {
		server.URL, server.Command = "", flag.Args()
	}
	if err := run(server, *question, *list); err != nil {
		log.Fatal(err)
	}
}

func run(server mcp.Server, question string, list bool) error {
	ctx := context.Background()
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := mcp.Connect(connectCtx, server)
	if err != nil {
		return err
	}
	defer conn.Close()
	tools, err := conn.Tools(connectCtx)
	if err != nil {
		return err
	}
	if list {
		for _, t := range tools {
			fmt.Printf("%s %s\n", t.Name, t.Parameters)
		}
		return nil
	}

	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-5"),
		Tools: tools,
		Loop:  minyan.LoopConfig{StreamOptions: minyan.StreamOptions{PromptCaching: true}},
	})
	a.Subscribe(func(e minyan.Event) {
		switch {
		case e.Type == minyan.EventToolStart:
			fmt.Printf("[tool] %s %s\n", e.ToolName, e.Args)
		case e.Type == minyan.EventMessageEnd && e.Message.Role == minyan.RoleAssistant:
			u := e.Message.Usage
			fmt.Printf("[usage] input %d, cache read %d, cache write %d\n", u.InputTokens, u.CacheReadTokens, u.CacheWriteTokens)
		}
	})
	reply, err := a.Prompt(ctx, question)
	if err != nil {
		return err
	}
	fmt.Println(reply.Text())
	return nil
}
