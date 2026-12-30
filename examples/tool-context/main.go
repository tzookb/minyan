// Command tool-context shows how to pass request data, here the user and their device, to tools.
//
// Put it on the context.Context you pass to Prompt. The same ctx reaches every tool and hook.
// The model never sees it, unless a tool puts it in its result.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-context
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/examples/internal/trace"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// Request is your own type: put in it whatever your tools need.
type Request struct {
	User   User
	Device Device
}

type User struct {
	ID   string
	Name string
}

type Device struct {
	Mobile  bool
	Browser string
	IP      string
}

type requestKey struct{}

func WithRequest(ctx context.Context, req Request) context.Context {
	return context.WithValue(ctx, requestKey{}, req)
}

func RequestFrom(ctx context.Context) (Request, bool) {
	req, ok := ctx.Value(requestKey{}).(Request)
	return req, ok
}

func WhoAmITool() minyan.Tool {
	return minyan.NewTool("who_am_i", "Get the current user and the device they are on.",
		func(ctx context.Context, _ struct{}) (string, error) {
			req, ok := RequestFrom(ctx)
			if !ok {
				return "", errors.New("no request on context")
			}
			return fmt.Sprintf("user %s (%s), mobile: %v, browser: %s, ip: %s",
				req.User.ID, req.User.Name, req.Device.Mobile, req.Device.Browser, req.Device.IP), nil
		})
}

func main() {
	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-5"),
		Tools: []minyan.Tool{WhoAmITool()},
	})
	a.Subscribe(trace.Print)

	// In a server, build this from the HTTP request and pass r.Context().
	ctx := WithRequest(context.Background(), Request{
		User:   User{ID: "u1", Name: "Dana"},
		Device: Device{Mobile: true, Browser: "Safari", IP: "203.0.113.7"},
	})
	if _, err := a.Prompt(ctx, "Who am I, and what device am I on?"); err != nil {
		log.Fatal(err)
	}
}
