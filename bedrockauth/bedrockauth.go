// Package bedrockauth signs goai's Amazon Bedrock requests with the credentials of an aws.Config.
//
// goai's own bedrock.WithAccessKey and bedrock.WithSecretKey take fixed keys, so temporary
// credentials (IAM roles, SSO) stop working when they expire. They also mix with the environment:
// AWS_BEARER_TOKEN_BEDROCK wins over keys you pass, and AWS_SESSION_TOKEN is added to them. With this
// package every request asks cfg.Credentials, and only that.
package bedrockauth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/zendev-sh/goai/provider/bedrock"
)

// Options returns the goai options that make a Bedrock model use cfg's Region, Credentials and
// HTTPClient. Region and Credentials are required; without them requests fail. Pass the result to
// bedrock.AnthropicChat, bedrock.Chat or bedrock.Embedding.
//
// cfg.Credentials is asked on every request. config.LoadDefaultConfig returns a provider that
// caches and refreshes; wrap your own in aws.NewCredentialsCache if it is slow.
//
// Don't combine it with bedrock.WithHTTPClient or bedrock.WithBearerToken, which it uses itself.
func Options(cfg aws.Config) []bedrock.Option {
	return []bedrock.Option{
		bedrock.WithRegion(cfg.Region),
		// With a bearer token goai doesn't sign and ignores AWS keys in the environment. The
		// transport replaces it, so it is never sent.
		bedrock.WithBearerToken("replaced-by-bedrockauth"),
		bedrock.WithHTTPClient(&http.Client{Transport: &transport{cfg: cfg, signer: v4.NewSigner()}}),
	}
}

type transport struct {
	cfg    aws.Config
	signer *v4.Signer
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("bedrockauth: reading the request: %w", err)
		}
	}
	if t.cfg.Region == "" {
		return nil, errors.New("bedrockauth: aws.Config has no Region")
	}
	if t.cfg.Credentials == nil {
		return nil, errors.New("bedrockauth: aws.Config has no Credentials")
	}
	creds, err := t.cfg.Credentials.Retrieve(req.Context())
	if err != nil {
		return nil, fmt.Errorf("bedrockauth: getting AWS credentials: %w", err)
	}

	req = req.Clone(req.Context()) // a RoundTripper must not change the caller's request
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.Header.Del("Authorization")
	hash := sha256.Sum256(body)
	if err := t.signer.SignHTTP(req.Context(), creds, req, hex.EncodeToString(hash[:]), "bedrock", t.region(req.URL.Host), time.Now()); err != nil {
		return nil, fmt.Errorf("bedrockauth: signing the request: %w", err)
	}
	if t.cfg.HTTPClient != nil {
		return t.cfg.HTTPClient.Do(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// region is the one to sign for. goai calls another region than the configured one when a model ID
// such as "eu.anthropic..." asks for it, so the host decides.
func (t *transport) region(host string) string {
	if r, ok := strings.CutPrefix(host, "bedrock-runtime."); ok {
		if r, ok := strings.CutSuffix(r, ".amazonaws.com"); ok {
			return r
		}
	}
	return t.cfg.Region
}
