---
layer: client
owns:
  - "internal/client/**"
---

# Client Layer

> The only package that makes a network call. Every request goes through
> here, hand-written or spec-dispatched.

## Purpose

Issues HTTP requests, applies retry policy, redacts `--debug` output, and
normalizes every error response this API returns into one type. Nothing
outside this package touches `net/http` for talking to Flexprice. It also
carries the two credential modes: an API key, or a browser session (bearer
token plus environment). `internal/session` uses it too, for the sign-in
server's token and logout endpoints (`client.New` with the issuer as base URL).

## Key files
| File | Role |
|---|---|
| `client.go` | `Client`, `Options`, `TokenSource`, `New`, `Do`, `retryPolicy`, `sameOriginRedirect`, `--debug` redaction |
| `errors.go` | `APIError`, `NewAPIError` — normalizes three response envelope shapes |

## Request path

```
Do(ctx, method, path, query, body)
  → build *http.Request from the payload bytes, add Options.Header, then:
      API key  : x-api-key
      Session  : Authorization: Bearer <Session.Token(ctx)>,
                 plus X-Environment-ID when EnvironmentID is set
      neither  : no auth headers
    and User-Agent
  → retryablehttp with retryPolicy as CheckRetry
  → Session mode and a 401: Session.Renew(ctx), then send the request once more
  → non-2xx → NewAPIError(status, body, method, path), hints applied
  → 2xx → raw bytes returned as-is
```

## Credential modes

- `Options.APIKey` and `Options.Session` are mutually exclusive; `Do` returns
  an error if both are set. `Options.EnvironmentID` is only ever sent in
  Session mode, so an API key never travels with an environment header.
- `Session` is a `TokenSource` (`Token`, `Renew`), implemented by
  `internal/session.Manager`. `Token` renews an access token that is about to
  expire; `Renew` forces a new one after the API rejected the current one.
- A 401 in Session mode is renewed and replayed once, for every method: a 401
  means the request was not processed, so a replay cannot duplicate a write.
  The body is rebuilt from the payload bytes for the replay. A second 401 is
  returned as the error.
- `Options.Header` is for extra headers (the logout call's `apikey`). It can
  never carry credentials: `Authorization`, `x-api-key` and `X-Environment-ID`
  are dropped from it, so only the client's own logic sets them.
- `Options.EnvironmentHint` replaces the next-step text of a 403 whose message
  is one of the two environment messages ("Invalid or inaccessible
  environment", "You don't have access to this environment"). Other 403s are
  role denials.
- `Options.UnauthorizedHint` replaces the next-step text of a 401 that
  persists after the one renew-and-replay, in Session mode only.
- The default next step of a 401 or 403 is advice about API keys. In Session
  mode it is never shown (`APIError.noKeyAdvice`): a 401 or 403 that no hint
  covers shows the API's own message with no next step. Key mode keeps it.

## Patterns to follow

- Every request goes through `Do`. Do not add a second function that issues
  requests, even for a "simple" one-off call.
- Always thread `ctx` through — no request without a context.
- `Options.Timeout` defaults to 30s (`DefaultTimeout`) if unset; do not
  construct a `Client` with an unbounded timeout.

## Invariants (must hold)

- `retryPolicy` retries only `GET`/`HEAD`/`PUT`/`DELETE`/`OPTIONS` on 5xx or
  a transport error, plus `429` for every method. Never add POST/PATCH to
  the retried set without solving the duplicate-write problem first (see
  Pitfalls below).
- `--debug` redaction (`safeKeys` in `client.go`) is an allowlist, not a
  denylist. A field not on the list is redacted even if it looks harmless —
  do not "fix" a redacted field you want to see by widening the list without
  checking whether it can carry free text.
- Tokens never reach `--debug` output. Request and response bodies are dumped
  through the allowlist (an `access_token` or `refresh_token` field is not on
  it), and a form body (the OAuth `code`, `code_verifier` and refresh token)
  is never dumped at all, not even redacted by key. No header is dumped.
- `New`'s `BaseURL` handling returns an error via `c.baseErr` rather than
  panicking or silently defaulting — checked lazily on the first `Do` call so
  `New` itself has no error return.
- `sameOriginRedirect` refuses any redirect that changes scheme or host.
  Never relax this to "follow redirects" without re-checking that custom
  headers (`x-api-key`) can't be forwarded to a third party.

## Common pitfalls

- **Retrying a non-idempotent write can duplicate it.** The first
  implementation used `go-retryablehttp`'s default policy, which inspects
  only the status code, never the method — it retried `POST` exactly like
  `GET`. `CreateSubscriptionRequest` has no idempotency key at all, and where
  a body-level `idempotency_key` exists elsewhere, the server generates one
  containing a timestamp if the caller omits it, so it differs per attempt
  even though the retried body is byte-identical — server-side dedup does not
  save you. Fixed by `retryPolicy`; adding POST back to the retried methods
  re-opens this bug.
- **A malformed `--base-url` used to fail deep in the HTTP stack** with a
  confusing `unsupported protocol scheme ""` rather than naming the actual
  cause. `New` now validates `Scheme`/`Host` are present and surfaces a clear
  error instead.
- **`NewAPIError` used to let one malformed field discard an otherwise-valid
  message — a real, shipped bug.** It gated copying `Code`/`Message` on the
  *whole* `json.Unmarshal` call succeeding, but Go's decoder partially
  populates a struct even when one field type-mismatches. A body like
  `{"code":"validation_error","message":"plan_id is required","details":[]}`
  (details as an array, not the expected object) had its correctly-decoded
  `Code`/`Message` thrown away in favor of the generic `http.StatusText`
  fallback, purely because `details` didn't match. `envelope.Details` is now
  `json.RawMessage`, decoded lazily and best-effort — a mismatch there can no
  longer take sibling fields down with it. If you add a new field to
  `envelope`, decode it the same way rather than adding it to the struct
  that gates the whole parse.

- **The 401 replay is only safe because it is gated on Session mode and on
  a 401.** `retryPolicy` still refuses to retry POST/PATCH on 5xx or a
  transport error. Do not widen the replay to other statuses: a 5xx may mean
  the request was processed.
- **An environment header on an API-key request would be wrong, not just
  redundant.** Keys are bound to one environment. `withoutCredentials` and the
  Session-only `X-Environment-ID` are what enforce that; a discovery call
  (listing environments) builds a session client with no `EnvironmentID`.
- **A redirect could send the API key to any host, silently.** Go's
  `net/http` strips `Authorization`/`Cookie` on a cross-host redirect but
  forwards custom headers unconditionally, so a compromised or misconfigured
  origin returning a bare 302 walked off with `x-api-key`. Fixed by
  `sameOriginRedirect` as `CheckRedirect`. Its refusal is also excluded from
  `retryPolicy` — it's deterministic, so retrying only adds delay.

## Related layers

- `internal/spec` — builds the `*Request` this package's `Do` executes
- `internal/session`: implements `TokenSource`, and calls `client.New`/`Do`
  for the sign-in server
- `internal/cmd`: builds the API clients (`newAPIClient`,
  `newDiscoveryClient` in `root.go`) and calls `Do`
- `internal/exitcode` — `APIError.ExitCode()` maps into these constants
