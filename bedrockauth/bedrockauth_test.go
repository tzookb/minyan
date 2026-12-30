package bedrockauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/bedrock"
)

// recorder is an aws.HTTPClient that keeps the requests and answers with an error.
type recorder struct{ reqs []*http.Request }

func (r *recorder) Do(req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	if len(b) == 0 || int64(len(b)) != req.ContentLength {
		return nil, fmt.Errorf("body of %d bytes, ContentLength %d", len(b), req.ContentLength)
	}
	r.reqs = append(r.reqs, req)
	return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"message":"no"}`)), Request: req}, nil
}

func call(m provider.LanguageModel) error {
	_, err := m.DoStream(context.Background(), provider.GenerateParams{Messages: []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "hi"}}},
	}})
	return err
}

func TestSignsWithTheGivenCredentialsOnly(t *testing.T) {
	// What a developer's shell or a CI job may contain. None of it may be used.
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "env-bearer")
	t.Setenv("AWS_ACCESS_KEY_ID", "ENVKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_SESSION_TOKEN", "env-session")
	t.Setenv("AWS_REGION", "sa-east-1")
	t.Setenv("AWS_BEDROCK_BASE_URL", "")

	for name, chat := range map[string]func(string, ...bedrock.Option) provider.LanguageModel{
		"AnthropicChat": bedrock.AnthropicChat, "Chat": bedrock.Chat,
	} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			n := 0
			cfg := aws.Config{Region: "us-west-2", HTTPClient: rec, Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				n++
				c := aws.Credentials{AccessKeyID: fmt.Sprintf("KEY%d", n), SecretAccessKey: "secret"}
				if n == 2 { // rotated to temporary credentials
					c.SessionToken = "session2"
				}
				return c, nil
			})}
			m := chat("anthropic.claude-x-v1:0", Options(cfg)...)
			for range 2 {
				if err := call(m); err == nil {
					t.Fatal("want the error of the fake server")
				}
			}
			if len(rec.reqs) != 2 {
				t.Fatalf("got %d requests", len(rec.reqs))
			}
			for i, session := range []string{"", "session2"} {
				req := rec.reqs[i]
				want := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=KEY%d/", i+1)
				auth := req.Header.Get("Authorization")
				if !strings.HasPrefix(auth, want) || !strings.Contains(auth, "/us-west-2/bedrock/aws4_request") {
					t.Errorf("request %d: Authorization = %q", i, auth)
				}
				if got := req.Header.Get("X-Amz-Security-Token"); got != session {
					t.Errorf("request %d: session token = %q, want %q", i, got, session)
				}
				if req.URL.Host != "bedrock-runtime.us-west-2.amazonaws.com" {
					t.Errorf("request %d: host = %q", i, req.URL.Host)
				}
			}
		})
	}
}

func TestSignsForTheRegionGoaiCalls(t *testing.T) {
	t.Setenv("AWS_BEDROCK_BASE_URL", "")
	rec := &recorder{}
	creds := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "K", SecretAccessKey: "s"}, nil
	})
	_ = call(bedrock.AnthropicChat("eu.anthropic.claude-x", Options(aws.Config{Region: "us-west-2", Credentials: creds, HTTPClient: rec})...))
	if len(rec.reqs) != 1 {
		t.Fatalf("got %d requests", len(rec.reqs))
	}
	if auth := rec.reqs[0].Header.Get("Authorization"); !strings.Contains(auth, "/eu-west-1/bedrock/") || !strings.Contains(rec.reqs[0].URL.Host, "eu-west-1") {
		t.Errorf("host %q signed as %q", rec.reqs[0].URL.Host, auth)
	}
}

func TestErrors(t *testing.T) {
	denied := errors.New("token expired")
	failing := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return aws.Credentials{}, denied })
	for want, cfg := range map[string]aws.Config{
		"no Region":      {Credentials: failing},
		"no Credentials": {Region: "us-east-1"},
		"token expired":  {Region: "us-east-1", Credentials: failing},
	} {
		if err := call(bedrock.AnthropicChat("anthropic.claude-x", Options(cfg)...)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}
