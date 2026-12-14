package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/exitcode"
)

func TestClient_SendsAPIKeyHeader(t *testing.T) {
	var gotKey, gotEnv string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-api-key")
		gotEnv = r.Header.Get("x-environment-id")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk_test_123", Version: "1.2.3"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/customers", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if gotKey != "sk_test_123" {
		t.Errorf("x-api-key = %q, want %q", gotKey, "sk_test_123")
	}
	// API keys are environment-scoped; the CLI must never send this header. Design doc §6.
	if gotEnv != "" {
		t.Errorf("x-environment-id = %q, want empty", gotEnv)
	}
}

func TestClient_SendsIdentifiableUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "1.2.3"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if !strings.HasPrefix(ua, "flexprice-cli/1.2.3") {
		t.Errorf("User-Agent = %q, want prefix flexprice-cli/1.2.3", ua)
	}
}

func TestClient_ErrorStatusReturnsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		// The real envelope shape, verified against the live API.
		_, _ = w.Write([]byte(`{"code":"not_found","message":"Customer with ID c was not found",` +
			`"http_status_code":404,"details":{"customer_id":"c"}}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/missing", nil, nil)

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %T, want *APIError", err)
	}
	if apiErr.Status != http.StatusNotFound {
		t.Errorf("Status = %d, want 404", apiErr.Status)
	}
	if !strings.Contains(apiErr.Error(), "was not found") {
		t.Errorf("Error() = %q, want the API message surfaced", apiErr.Error())
	}
}

// A 5xx is retried; a 4xx is not, because retrying a client error just wastes time.
func TestClient_RetriesServerErrorsNotClientErrors(t *testing.T) {
	var serverHits, clientHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/boom" {
			serverHits++
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		clientHits++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"validation_error","message":"bad"}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t"})
	_, _ = c.Do(context.Background(), http.MethodGet, "/boom", nil, nil)
	_, _ = c.Do(context.Background(), http.MethodGet, "/bad", nil, nil)

	if serverHits < 2 {
		t.Errorf("server error hit %d times, want retries", serverHits)
	}
	if clientHits != 1 {
		t.Errorf("client error hit %d times, want exactly 1 (no retry)", clientHits)
	}
}

func TestRedact_IsAllowlistBased(t *testing.T) {
	in := map[string]any{
		"id":            "cust_1",
		"email":         "a@b.com",
		"secret_token":  "shhh",
		"something_new": "unanticipated",
	}
	out := Redact(in)
	if out["id"] != "cust_1" {
		t.Errorf("id was redacted, want preserved")
	}
	// Anything not on the allowlist is redacted, so unanticipated fields fail closed.
	if out["something_new"] != redacted {
		t.Errorf("something_new = %v, want %q", out["something_new"], redacted)
	}
	if out["secret_token"] != redacted {
		t.Errorf("secret_token = %v, want %q", out["secret_token"], redacted)
	}
}

// Diagnostics must never reach stdout, even under --debug, so
// `--output json > file.json` stays clean.
func TestClient_DebugOutputNeverReachesStdout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"cust_1","secret_token":"shhh"}`))
	}))
	defer srv.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = origStdout }()

	var debugBuf bytes.Buffer
	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t", Debug: true, DebugOut: &debugBuf})
	if _, err := c.Do(context.Background(), http.MethodPost, "/customers", nil, map[string]string{"name": "a"}); err != nil {
		t.Fatalf("Do: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	os.Stdout = origStdout

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	if len(captured) != 0 {
		t.Errorf("stdout captured %q, want empty — diagnostics must go to debugW, not stdout", captured)
	}
	if debugBuf.Len() == 0 {
		t.Fatal("debugW is empty, want request/response dumps — test didn't actually exercise debug output")
	}
}

// A retry must re-send the body, not an already-drained reader. Safe only
// because retryablehttp snapshots the concrete *bytes.Reader it is given.
func TestClient_RetriedPUTResendsSameBody(t *testing.T) {
	var attempt int32
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		n := atomic.AddInt32(&attempt, 1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodPut, "/customers", nil, map[string]string{"name": "acme"})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("server saw %d requests, want 2 (one retry)", len(bodies))
	}
	want := `{"name":"acme"}`
	for i, b := range bodies {
		if b != want {
			t.Errorf("attempt %d body = %q, want %q", i+1, b, want)
		}
	}
}

// httptest's URL has an empty path, so other tests can't catch a join bug
// against a base URL that itself carries one.
func TestClient_JoinsPathAgainstBaseURLWithPath(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL + "/v1", APIKey: "k", Version: "t"})
	q := url.Values{"limit": []string{"10"}, "external_id": []string{"a b"}}
	if _, err := c.Do(context.Background(), http.MethodGet, "/customers/cust_1", q, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}

	if gotPath != "/v1/customers/cust_1" {
		t.Errorf("path = %q, want %q", gotPath, "/v1/customers/cust_1")
	}
	wantQuery := url.Values{"limit": []string{"10"}, "external_id": []string{"a b"}}.Encode()
	if gotQuery != wantQuery {
		t.Errorf("query = %q, want %q", gotQuery, wantQuery)
	}
}

// The server may have committed before failing, so a retried POST can duplicate
// a subscription, invoice or payment.
func TestClient_DoesNotRetryPOSTOnServerError(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t"})
	_, _ = c.Do(context.Background(), http.MethodPost, "/subscriptions", nil, map[string]any{"plan_id": "p"})

	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("POST hit the server %d times, want exactly 1 (no retry)", got)
	}
}

// 429 is retried for any method: the server is explicitly saying it did not
// process the request.
func TestClient_RetriesPOSTOnRateLimit(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodPost, "/events", nil, map[string]any{"n": 1}); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got < 2 {
		t.Errorf("POST hit the server %d times, want a retry after 429", got)
	}
}

func TestNew_MalformedBaseURLFailsWithAClearMessage(t *testing.T) {
	c := New(Options{BaseURL: "not-a-url", APIKey: "k", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	if err == nil {
		t.Fatal("want an error for a malformed base URL")
	}
	if !strings.Contains(err.Error(), "base URL") {
		t.Errorf("err = %q, want it to name the base URL as the cause", err)
	}
}

// A compromised or misconfigured origin could 302 to an attacker host and
// walk off with the API key, since Go forwards custom headers on redirect.
func TestClient_RefusesCrossOriginRedirect(t *testing.T) {
	var evilGotKey string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilGotKey = r.Header.Get("x-api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer origin.Close()

	c := New(Options{BaseURL: origin.URL, APIKey: "sk_live_secret"})
	_, err := c.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	if err == nil {
		t.Fatal("Do: want an error refusing the cross-origin redirect, got nil")
	}
	if evilGotKey != "" {
		t.Errorf("cross-origin server received x-api-key = %q, want the key never sent", evilGotKey)
	}
}

// The refusal is deterministic, so retrying it 3x with backoff is pure delay.
func TestClient_DoesNotRetryCrossOriginRedirectRefusal(t *testing.T) {
	var hits int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer origin.Close()

	c := New(Options{BaseURL: origin.URL, APIKey: "sk_live_secret"})
	start := time.Now()
	_, err := c.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("Do: want an error, got nil")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("origin hit %d times, want exactly 1 (no retry of a deterministic refusal)", got)
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("Do took %s; retries appear to have run despite the deterministic refusal", elapsed)
	}
}

// A same-origin redirect (e.g. trailing-slash normalization) is not a leak
// and must still be followed.
func TestClient_FollowsSameOriginRedirect(t *testing.T) {
	var finalGotKey string
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("/v1/customers", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/v1/customers/", http.StatusFound)
	})
	mux.HandleFunc("/v1/customers/", func(w http.ResponseWriter, r *http.Request) {
		finalGotKey = r.Header.Get("x-api-key")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	c := New(Options{BaseURL: srv.URL + "/v1", APIKey: "sk_live_secret"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/customers", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if finalGotKey != "sk_live_secret" {
		t.Errorf("x-api-key after same-origin redirect = %q, want %q", finalGotKey, "sk_live_secret")
	}
}

// Free-text fields must not be allowlisted: a server interpolates customer data
// into them.
func TestRedact_DoesNotAllowlistFreeTextFields(t *testing.T) {
	out := Redact(map[string]any{
		"id":      "cust_1",
		"message": "Customer ada@example.com owes 500 on card 4111111111111111",
		"name":    "Ada Lovelace",
	})
	if out["id"] != "cust_1" {
		t.Errorf("id was redacted, want preserved")
	}
	for _, k := range []string{"message", "name"} {
		if out[k] != redacted {
			t.Errorf("%s = %v, want redacted", k, out[k])
		}
	}
}

// fakeSession hands out numbered tokens: tok-1 first, then tok-2 after each Renew.
type fakeSession struct {
	renews   int
	renewErr error
}

func (f *fakeSession) Token(context.Context) (string, error) {
	return fmt.Sprintf("tok-%d", f.renews+1), nil
}

func (f *fakeSession) Renew(context.Context) (string, error) {
	if f.renewErr != nil {
		return "", f.renewErr
	}
	f.renews++
	return fmt.Sprintf("tok-%d", f.renews+1), nil
}

func TestClient_SessionModeSendsTokenAndEnvironment(t *testing.T) {
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, EnvironmentID: "env_1", Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := h.Get("Authorization"); got != "Bearer tok-1" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer tok-1")
	}
	if got := h.Get("X-Environment-ID"); got != "env_1" {
		t.Errorf("X-Environment-ID = %q, want env_1", got)
	}
	if _, ok := h["X-Api-Key"]; ok {
		t.Errorf("x-api-key sent in session mode: %q", h.Get("x-api-key"))
	}
}

func TestClient_SessionModeOmitsEnvironmentWhenUnset(t *testing.T) {
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/v1/environments", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if _, ok := h["X-Environment-Id"]; ok {
		t.Errorf("X-Environment-ID sent without an environment: %q", h.Get("X-Environment-ID"))
	}
}

func TestClient_APIKeyModeNeverSendsEnvironment(t *testing.T) {
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", EnvironmentID: "env_1", Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := h.Get("x-api-key"); got != "sk" {
		t.Errorf("x-api-key = %q, want sk", got)
	}
	for _, name := range []string{"X-Environment-Id", "Authorization"} {
		if _, ok := h[name]; ok {
			t.Errorf("%s sent in API key mode: %q", name, h[name])
		}
	}
}

func TestClient_NoCredentialsSendsNoAuthHeaders(t *testing.T) {
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	for _, name := range []string{"X-Api-Key", "Authorization", "X-Environment-Id"} {
		if _, ok := h[name]; ok {
			t.Errorf("header %s sent with no credentials: %q", name, h[name])
		}
	}
}

func TestClient_RejectsAPIKeyAndSessionTogether(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", Session: &fakeSession{}, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err == nil {
		t.Fatal("Do succeeded with both APIKey and Session, want error")
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("server hit %d times, want 0", n)
	}
}

func TestClient_SessionRenewsOnceOn401AndReplaysSameBody(t *testing.T) {
	type seen struct{ auth, body, method, ctype string }
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Header.Get("Authorization"), string(b), r.Method, r.Header.Get("Content-Type")})
		if len(got) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"cust_1"}`))
	}))
	defer srv.Close()

	sess := &fakeSession{}
	c := New(Options{BaseURL: srv.URL, Session: sess, Version: "t"})
	raw, err := c.Do(context.Background(), http.MethodPost, "/customers", nil, map[string]string{"name": "Acme"})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if string(raw) != `{"id":"cust_1"}` {
		t.Errorf("body = %s", raw)
	}
	if sess.renews != 1 {
		t.Fatalf("renews = %d, want 1", sess.renews)
	}
	if len(got) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(got))
	}
	want := `{"name":"Acme"}`
	if got[0].body != want || got[1].body != want {
		t.Errorf("bodies = %q then %q, want %q both times", got[0].body, got[1].body, want)
	}
	if got[0].auth != "Bearer tok-1" || got[1].auth != "Bearer tok-2" {
		t.Errorf("auth = %q then %q", got[0].auth, got[1].auth)
	}
	if got[1].method != http.MethodPost || got[1].ctype != "application/json" {
		t.Errorf("replay = %s %q", got[1].method, got[1].ctype)
	}
}

func TestClient_SessionSecond401IsReturnedAsIs(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"nope"}`))
	}))
	defer srv.Close()

	sess := &fakeSession{}
	c := New(Options{BaseURL: srv.URL, Session: sess, Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want a 401 APIError", err)
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("server hit %d times, want 2 (original plus one replay)", n)
	}
	if sess.renews != 1 {
		t.Errorf("renews = %d, want 1", sess.renews)
	}
}

func TestClient_SessionRenewFailureIsReturned(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	ended := errors.New("session ended")
	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{renewErr: ended}, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); !errors.Is(err, ended) {
		t.Fatalf("err = %v, want the renew error", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("server hit %d times, want 1", n)
	}
}

func TestClient_APIKeyModeDoesNotReplayOn401(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err == nil {
		t.Fatal("want an error")
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("server hit %d times, want 1", n)
	}
}

func TestClient_EnvironmentHintOnlyForEnvironment403s(t *testing.T) {
	const hint = "run: flexprice switch"
	cases := []struct {
		name     string
		status   int
		body     string
		wantHint bool
	}{
		{"invalid environment", 403, `{"error":"Access denied","message":"Invalid or inaccessible environment"}`, true},
		{"restricted environment", 403, `{"error":"Access denied","message":"You don't have access to this environment"}`, true},
		{"role denial", 403, `{"error":"Access denied","message":"insufficient permissions"}`, false},
		{"401 with the same message", 401, `{"message":"Invalid or inaccessible environment"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, EnvironmentID: "e", EnvironmentHint: hint, Version: "t"})
			_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %v, want APIError", err)
			}
			if has := strings.Contains(apiErr.Error(), hint); has != tc.wantHint {
				t.Errorf("hint present = %v, want %v:\n%s", has, tc.wantHint, apiErr.Error())
			}
			if tc.wantHint && strings.Contains(apiErr.Error(), "whoami") {
				t.Errorf("default key advice should be replaced:\n%s", apiErr.Error())
			}
		})
	}
}

// A session carries no key, so the key advice never ends a session's error: a
// 403 that is not about the environment, or a 401 with no hint of its own,
// shows the API's message alone.
func TestClient_SessionErrorsHaveNoKeyAdvice(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"role denial", http.StatusForbidden, `{"message":"insufficient permissions"}`},
		{"401 without a hint", http.StatusUnauthorized, `{"message":"nope"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, EnvironmentHint: "run: flexprice switch", Version: "t"})
			_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %v, want APIError", err)
			}
			want := fmt.Sprintf("GET /x failed (HTTP %d)\n  %s", tc.status, apiErr.Message)
			if got := apiErr.Error(); got != want {
				t.Errorf("error:\n%s\nwant:\n%s", got, want)
			}
			if apiErr.ExitCode() != exitcode.Auth {
				t.Errorf("exit code = %d, want %d", apiErr.ExitCode(), exitcode.Auth)
			}
		})
	}
}

func TestClient_KeyRoleDenialKeepsTheKeyAdvice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"insufficient permissions"}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Your key may be invalid or from a different region. Check: flexprice whoami") {
		t.Fatalf("want the key advice, got %v", err)
	}
}

func TestClient_EnvironmentHintIgnoredWithoutOne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Invalid or inaccessible environment"}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "flexprice whoami") {
		t.Fatalf("want the default next step, got %v", err)
	}
}

func TestClient_FormBodyIsURLEncoded(t *testing.T) {
	var ct string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		form = r.PostForm
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	want := url.Values{"grant_type": {"authorization_code"}, "code": {"c"}}
	c := New(Options{BaseURL: srv.URL, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodPost, "/token", nil, want); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if ct != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", ct)
	}
	if form.Encode() != want.Encode() {
		t.Errorf("server parsed form %q, want %q", form.Encode(), want.Encode())
	}
}

func TestClient_DebugNeverPrintsSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"at-secret","refresh_token":"rt-secret","api_key":"sk-secret"}`))
	}))
	defer srv.Close()

	var debugBuf bytes.Buffer
	sess := &secretSession{}
	c := New(Options{BaseURL: srv.URL, Session: sess, Version: "t", Debug: true, DebugOut: &debugBuf})
	form := url.Values{"code": {"code-secret"}, "code_verifier": {"ver-secret"}, "refresh_token": {"rt-in-secret"}}
	if _, err := c.Do(context.Background(), http.MethodPost, "/token", nil, form); err != nil {
		t.Fatalf("Do: %v", err)
	}

	out := debugBuf.String()
	if out == "" {
		t.Fatal("debug output is empty, test did not exercise debug dumps")
	}
	for _, secret := range []string{"tok-secret", "code-secret", "ver-secret", "rt-in-secret", "at-secret", "rt-secret", "sk-secret"} {
		if strings.Contains(out, secret) {
			t.Errorf("debug output contains %q:\n%s", secret, out)
		}
	}
}

type secretSession struct{}

func (secretSession) Token(context.Context) (string, error) { return "tok-secret", nil }
func (secretSession) Renew(context.Context) (string, error) { return "tok-secret", nil }

func TestClient_SendsExtraHeadersWithoutOverridingItsOwn(t *testing.T) {
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	extra := http.Header{}
	extra.Set("apikey", "anon")
	extra.Set("Authorization", "Bearer forged")
	extra.Set("User-Agent", "forged")
	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, Header: extra, Version: "t"})
	if _, err := c.Do(context.Background(), http.MethodPost, "/logout", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := h.Get("apikey"); got != "anon" {
		t.Errorf("apikey = %q, want anon", got)
	}
	if got := h.Values("Authorization"); len(got) != 1 || got[0] != "Bearer tok-1" {
		t.Errorf("Authorization = %q, want only the session's token", got)
	}
	if got := h.Values("User-Agent"); len(got) != 1 || got[0] != "flexprice-cli/t" {
		t.Errorf("User-Agent = %q, want only the client's", got)
	}
}

func TestClient_HeaderNeverCarriesCredentials(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		want map[string][]string
	}{
		{"api key", Options{APIKey: "sk"}, map[string][]string{"X-Api-Key": {"sk"}}},
		{"session", Options{Session: &fakeSession{}}, map[string][]string{"Authorization": {"Bearer tok-1"}}},
		{"session with environment", Options{Session: &fakeSession{}, EnvironmentID: "env_1"},
			map[string][]string{"Authorization": {"Bearer tok-1"}, "X-Environment-Id": {"env_1"}}},
		{"no credentials", Options{}, map[string][]string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var h http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h = r.Header.Clone()
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			o := tc.opts
			o.BaseURL, o.Version = srv.URL, "t"
			o.Header = http.Header{
				"authorization":    {"Bearer forged"},
				"x-api-key":        {"sk_forged"},
				"X-Environment-ID": {"env_forged"},
				"Apikey":           {"anon"},
			}
			if _, err := New(o).Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
				t.Fatalf("Do: %v", err)
			}
			for _, name := range []string{"Authorization", "X-Api-Key", "X-Environment-Id"} {
				if got := h.Values(name); !reflect.DeepEqual(got, tc.want[name]) {
					t.Errorf("%s = %q, want %q", name, got, tc.want[name])
				}
			}
			if got := h.Get("apikey"); got != "anon" {
				t.Errorf("apikey = %q, want anon", got)
			}
		})
	}
}

func TestClient_UnauthorizedHintReplacesTheNextStepOfAPersisting401(t *testing.T) {
	const hint = "your session has ended; run: flexprice login"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"nope"}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, UnauthorizedHint: hint, Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want a 401 APIError", err)
	}
	if !strings.Contains(apiErr.Error(), hint) || strings.Contains(apiErr.Error(), "whoami") {
		t.Errorf("want the hint instead of the key advice:\n%s", apiErr.Error())
	}
	if apiErr.ExitCode() != exitcode.Auth {
		t.Errorf("exit code = %d, want %d", apiErr.ExitCode(), exitcode.Auth)
	}
}

func TestClient_UnauthorizedHintAppliesToA401Only(t *testing.T) {
	const hint = "your session has ended; run: flexprice login"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"insufficient permissions"}`))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, Session: &fakeSession{}, UnauthorizedHint: hint, Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	if err == nil || strings.Contains(err.Error(), hint) {
		t.Fatalf("a 403 must not carry the 401 hint: %v", err)
	}
}

func TestClient_UnauthorizedHintIgnoredWithAnAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk", UnauthorizedHint: "session hint", Version: "t"})
	_, err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
	if err == nil || strings.Contains(err.Error(), "session hint") || !strings.Contains(err.Error(), "flexprice whoami") {
		t.Fatalf("want the default key advice, got %v", err)
	}
}
