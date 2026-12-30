package main

import (
	"context"
	"testing"

	"github.com/tzookb/minyan"
)

func TestRequestReachesTool(t *testing.T) {
	dana := WithRequest(context.Background(), Request{
		User:   User{ID: "u1", Name: "Dana"},
		Device: Device{Mobile: true, Browser: "Safari", IP: "203.0.113.7"},
	})
	tests := []struct {
		name    string
		ctx     context.Context
		want    string
		wantErr bool
	}{
		{name: "request on context", ctx: dana, want: "user u1 (Dana), mobile: true, browser: Safari, ip: 203.0.113.7"},
		{name: "no request on context", ctx: context.Background(), want: "no request on context", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := minyan.LoopConfig{Stream: scriptedModel(call{"who_am_i", `{}`})}
			res := toolResults(minyan.RunLoop(tt.ctx, []minyan.Message{minyan.User("go")},
				&minyan.Context{Tools: []minyan.Tool{WhoAmITool()}}, cfg, nil))
			if len(res) != 1 {
				t.Fatalf("got %d tool results, want 1", len(res))
			}
			if res[0].Text() != tt.want || res[0].IsError != tt.wantErr {
				t.Errorf("result = %q, IsError = %v", res[0].Text(), res[0].IsError)
			}
		})
	}
}
