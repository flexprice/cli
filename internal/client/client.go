package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	retryablehttp "github.com/hashicorp/go-retryablehttp"
)

const redacted = "[redacted]"

// Fields safe to print under --debug. Free-text fields are excluded: servers
// interpolate dynamic content into them, which could leak.
var safeKeys = map[string]bool{
	"id": true, "object": true, "status": true, "type": true,
	"created_at": true, "updated_at": true, "currency": true, "amount": true,
	"external_id": true, "lookup_key": true, "environment_id": true,
	"tenant_id": true, "code": true,
	"has_more": true, "iter_first_key": true, "iter_last_key": true, "total": true,
}

// methodKey carries the request method into CheckRetry, which otherwise cannot
// see it when the transport fails and there is no response to inspect.
type methodKey struct{}

// idempotentMethods can be repeated without creating a second resource.
var idempotentMethods = map[string]bool{
	"GET": true, "HEAD": true, "PUT": true, "DELETE": true, "OPTIONS": true,
}

// retryablehttp retries by status alone; this refuses non-idempotent methods
// since a retried POST can double-create billing objects.
func retryPolicy(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if errors.Is(err, errCrossOriginRedirect) {
		return false, err // deterministic refusal; retrying can't change it
	}
	if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		return true, nil
	}
	if method, _ := ctx.Value(methodKey{}).(string); !idempotentMethods[strings.ToUpper(method)] {
		return false, err
	}
	return retryablehttp.DefaultRetryPolicy(ctx, resp, err)
}

// errCrossOriginRedirect lets retryPolicy detect the refusal below without
// string-matching retryablehttp's private "too many redirects" regex.
var errCrossOriginRedirect = errors.New("refused cross-origin redirect")

// Go strips Authorization/Cookie on a cross-host redirect but forwards custom
// headers (x-api-key) unconditionally, so a compromised origin could 302 the
// key to any host. Only same scheme+host redirects are followed.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	orig := via[0].URL
	if req.URL.Scheme != orig.Scheme || req.URL.Host != orig.Host {
		return fmt.Errorf("%w: %s -> %s would leak the API key",
			errCrossOriginRedirect, orig.Host, req.URL.Host)
	}
	return nil
}

// TokenSource supplies the bearer token for a signed-in session.
type TokenSource interface {
	// Token returns a valid access token, renewing it first if it is about to expire.
	Token(ctx context.Context) (string, error)
	// Renew forces a new access token. Called after the API rejected the current one.
	Renew(ctx context.Context) (string, error)
}

// environmentMessages are the 403 messages the API uses when the requested
// environment is unknown, foreign or restricted. Other 403s are role denials.
var environmentMessages = map[string]bool{
	"Invalid or inaccessible environment":       true,
	"You don't have access to this environment": true,
}

type Options struct {
	BaseURL string
	APIKey  string
	// Session authenticates with a bearer token and renews it once on a 401.
	// Mutually exclusive with APIKey. With neither, no auth headers are sent.
	Session TokenSource
	// Sent as X-Environment-ID, in Session mode only.
	EnvironmentID string
	// Replaces the next-step text of a 403 that reports an environment problem.
	// In Session mode any other 401 or 403 has no next step unless a hint
	// applies: the default one is about API keys.
	EnvironmentHint string
	// Replaces the next-step text of a 401 that persists after the session's
	// one renew-and-replay.
	UnauthorizedHint string
	// Header is added to every request. It can never carry credentials or the
	// environment: Authorization, x-api-key and X-Environment-ID are dropped
	// from it, and the client's own headers replace any of the same name.
	Header  http.Header
	Version string
	Debug   bool
	// Zero means DefaultTimeout. Without it a stalled connection can hang forever.
	Timeout time.Duration
	// DebugOut receives --debug dumps. Never stdout: data goes to stdout so that
	// `--output json > file` stays clean.
	DebugOut io.Writer
}

// DefaultTimeout bounds a whole request including retries.
const DefaultTimeout = 30 * time.Second

type Client struct {
	base     *url.URL
	apiKey   string
	session  TokenSource
	envID    string
	envHint  string
	authHint string
	header   http.Header
	version  string
	debug    bool
	debugW   io.Writer
	http     *retryablehttp.Client
	// Defers a malformed BaseURL to the first Do call, since New has no error return.
	baseErr error
}

func New(o Options) *Client {
	c := &Client{
		apiKey:   o.APIKey,
		session:  o.Session,
		envID:    o.EnvironmentID,
		envHint:  o.EnvironmentHint,
		authHint: o.UnauthorizedHint,
		header:   withoutCredentials(o.Header),
		version:  o.Version,
		debug:    o.Debug,
		debugW:   o.DebugOut,
	}

	base, err := url.Parse(strings.TrimRight(o.BaseURL, "/"))
	switch {
	case err != nil:
		c.baseErr = fmt.Errorf("invalid base URL %q: %w", o.BaseURL, err)
	case base.Scheme == "" || base.Host == "":
		c.baseErr = fmt.Errorf("invalid base URL %q: expected a scheme and host, for example https://us.api.flexprice.io/v1", o.BaseURL)
	}
	if base == nil {
		base = &url.URL{}
	}
	c.base = base

	timeout := o.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}

	rc := retryablehttp.NewClient()
	rc.RetryMax = 3
	rc.RetryWaitMin = 200 * time.Millisecond
	rc.RetryWaitMax = 3 * time.Second
	rc.Logger = nil // retryablehttp logs to stderr by default; the CLI owns its output
	rc.CheckRetry = retryPolicy
	rc.HTTPClient.Timeout = timeout
	rc.HTTPClient.CheckRedirect = sameOriginRedirect
	c.http = rc

	return c
}

// credentialHeaders are set only by the client itself, from APIKey, Session
// and EnvironmentID, so Options.Header can't break the rule that an API key
// never travels with an environment header.
var credentialHeaders = map[string]bool{
	"Authorization": true, "X-Api-Key": true, "X-Environment-Id": true,
}

func withoutCredentials(h http.Header) http.Header {
	out := http.Header{}
	for name, values := range h {
		if !credentialHeaders[http.CanonicalHeaderKey(name)] {
			out[name] = append([]string(nil), values...)
		}
	}
	return out
}

// Returns the raw body alongside any *APIError so JSON callers can still emit
// the error envelope. Pass a literal nil for body, not a typed nil pointer.
// A url.Values body is sent form-encoded.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	if c.baseErr != nil {
		return nil, c.baseErr
	}
	if c.apiKey != "" && c.session != nil {
		return nil, errors.New("client has both an API key and a session; use one")
	}
	ctx = context.WithValue(ctx, methodKey{}, method)

	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}

	var payload []byte
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case url.Values:
		// Form fields are OAuth secrets (code, code_verifier), so they are
		// never dumped, not even redacted by key.
		payload = []byte(b.Encode())
		contentType = "application/x-www-form-urlencoded"
		c.debugf("request body: <form, redacted>")
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
		payload = raw
		c.dump("request body", raw)
	}

	var token string
	if c.session != nil {
		t, err := c.session.Token(ctx)
		if err != nil {
			return nil, err
		}
		token = t
	}

	raw, status, err := c.send(ctx, method, path, u.String(), payload, contentType, token)
	if err != nil {
		return nil, err
	}
	// A 401 means the request was not processed, so replaying it is safe for
	// every method. Once only: a second 401 is the caller's to report.
	if status == http.StatusUnauthorized && c.session != nil {
		t, err := c.session.Renew(ctx)
		if err != nil {
			return nil, err
		}
		raw, status, err = c.send(ctx, method, path, u.String(), payload, contentType, t)
		if err != nil {
			return nil, err
		}
	}

	if status < 200 || status >= 300 {
		apiErr := NewAPIError(status, raw, method, path)
		apiErr.noKeyAdvice = c.session != nil
		if status == http.StatusForbidden && c.envHint != "" && environmentMessages[apiErr.Message] {
			apiErr.hint = c.envHint
		}
		if status == http.StatusUnauthorized && c.session != nil && c.authHint != "" {
			apiErr.hint = c.authHint
		}
		return raw, apiErr
	}
	return raw, nil
}

// send issues one attempt. The request is built from payload bytes each time so
// a replay never reuses a consumed body.
func (c *Client) send(ctx context.Context, method, path, target string, payload []byte, contentType, token string) ([]byte, int, error) {
	var rd any
	if payload != nil {
		rd = payload
	}
	req, err := retryablehttp.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	for name, values := range c.header {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	// The environment header exists only in session mode: an API key is
	// environment-scoped, so x-environment-id is never sent with one. Design doc §6.
	switch {
	case c.session != nil:
		req.Header.Set("Authorization", "Bearer "+token)
		if c.envID != "" {
			req.Header.Set("X-Environment-ID", c.envID)
		}
	case c.apiKey != "":
		req.Header.Set("x-api-key", c.apiKey)
	}
	req.Header.Set("User-Agent", "flexprice-cli/"+c.version)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", contentType)
	}

	c.debugf("%s %s", method, target)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("read response: %w", err)
	}
	c.dump("response body", raw)
	return raw, resp.StatusCode, nil
}

func (c *Client) debugf(format string, args ...any) {
	if !c.debug || c.debugW == nil {
		return
	}
	fmt.Fprintf(c.debugW, "> "+format+"\n", args...)
}

// dump prints a redacted view of a JSON payload under --debug.
func (c *Client) dump(label string, raw []byte) {
	if !c.debug || c.debugW == nil {
		return
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		fmt.Fprintf(c.debugW, "> %s: <%d bytes, not JSON>\n", label, len(raw))
		return
	}
	b, _ := json.MarshalIndent(redactAny(v), "> ", "  ")
	fmt.Fprintf(c.debugW, "> %s:\n> %s\n", label, b)
}

// Redact returns a copy of m with every value not on the allowlist replaced.
func Redact(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !safeKeys[k] {
			out[k] = redacted
			continue
		}
		out[k] = redactAny(v)
	}
	return out
}

func redactAny(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return Redact(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redactAny(e)
		}
		return out
	default:
		return v
	}
}
