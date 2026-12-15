---
layer: auth
owns:
  - "internal/auth/**"
---

# Auth Layer

> The building blocks of browser sign-in. Makes no outbound call: the code
> exchange and every other request to the sign-in server live in
> `internal/session`, through `internal/client`.

## Purpose

Everything `flexprice login` needs before it has a code: a PKCE verifier and
challenge, a state value, the authorize URL, a loopback listener that receives
the browser's redirect, the per-region sign-in settings, and helpers that read
the email and chosen environment out of an access token. The only inbound
socket is the listener, bound to `127.0.0.1`.

## Key files
| File | Role |
|---|---|
| `pkce.go` | `NewVerifier`, `NewState`, `Challenge` (S256), `AuthorizeURL` |
| `listener.go` | `Listen`, `Listener.Wait`/`Close`/`RedirectURI`: the loopback redirect receiver |
| `callback.go` | `CodeFromQuery`, `Callback` (code plus optional environment id), `ErrDenied`, `ErrStateMismatch`, `ErrNoCode` |
| `regions.go` | `RegionConfig`, `ForRegion`: issuer, client id, fixed ports, optional anon key and console URL per region |
| `token.go` | `EmailFromToken`, `EnvironmentFromToken`: unverified claim reads |
| `browser.go` | `InSSH`, `BrowserCommand`, `OpenBrowser` |
| `page.go` | What the browser sees after the redirect: a redirect to the portal's done page, or a plain-text reply when there is no portal address |

## Patterns to follow

- `ForRegion` returns `ok == false` for a region whose `ClientID` is empty.
  A region whose OAuth app isn't registered yet has an empty client id, and
  `login` then falls back to the API key prompt. Do not treat an empty id as
  an error.
- `loopbackPorts` must match the redirect URIs registered on each region's
  OAuth app (`http://127.0.0.1:<port>/callback`). The sign-in server compares
  them exactly, port included, so register a new port in every region before
  adding it here.
- `AnonKey` is the project's public anon key, the one the portal ships. Never
  put a `service_role` or secret key in the table (a test enforces it).
- `FLEXPRICE_AUTH_ISSUER` plus `FLEXPRICE_AUTH_CLIENT_ID` (and optionally
  `FLEXPRICE_AUTH_PORTS`, `FLEXPRICE_AUTH_CONSOLE_URL`) override the table for
  any region, for development only.
- `RegionConfig.ConsoleURL` is the portal's origin. `Wait` takes it: when it
  is an absolute `http` or `https` URL, the handler answers `303 See Other`
  to `<ConsoleURL>/cli/authorized`, with `?status=cancelled`, `wrong-link` or
  `failed` for those outcomes and no status for success. Otherwise it answers
  in plain text. The address is built with `net/url` from the region config
  and a status constant, never from the request. Every region with a
  `ClientID` must have a `ConsoleURL` (a test enforces it), so the plain-text
  reply is only seen with the development override.
- `/callback` may carry `environment_id`. `CodeFromQuery` keeps it only when
  state and code are valid and it matches `^[A-Za-z0-9_-]{1,128}$`; `Wait`
  returns it in `Callback`. `login` prefers it to the token's
  `mcp_environments` value, and checks both against `GET /environments`.
- `Listen` takes a port list: the first free port wins, an empty list means
  any free port, and all-busy is an error naming the ports.
- `OpenBrowser` starts the browser without a shell, so the URL is never
  interpreted.

## Invariants (must hold)

- The listener binds `127.0.0.1` only and serves only `GET /callback`.
- `CodeFromQuery` checks `state` first, with a constant-time compare, before it
  looks at `error` or `code`. A forged callback can never produce any outcome
  but a state mismatch.
- `EnvironmentFromToken` reads `user_metadata.mcp_environments` only, and
  never the top-level `environment_id` claim.
- Nothing in this package reads or writes the keychain or the config file, or
  makes an outbound network call. The inbound loopback socket is the one
  network use.

## Common pitfalls

- **`Close` must `Shutdown` before it closes the listener.** The callback
  handler delivers its result and then answers the browser (the redirect or
  the plain-text reply). A hard close first would cut that response off and
  the browser tab would show a connection error even though login worked.
  `Close` shuts down gracefully for
  up to 2 seconds, falls back to `Close` on the server only if that fails, and
  then closes the listener.
- **A callback with the wrong state is answered and ignored; `Wait` keeps
  waiting.** Any local process can hit the loopback port, so an unrelated
  request must not end the login. Only a callback with the matching state
  (a code, a denial or an error) is delivered, and only the first one.
- **An empty state fails closed.** `Wait` records the state it is given, and
  `CodeFromQuery` treats an empty wanted state as a mismatch, so a callback
  that arrives before `Wait` has set one, or a caller that passes `""`, is
  refused rather than accepted.
- **Never read the top-level `environment_id` claim.** The API binds a token
  that carries it to that environment, and a bound environment beats the
  `X-Environment-ID` header, which would make `flexprice switch` useless. The
  consent page's choice travels in `user_metadata.mcp_environments`, keyed by
  the token's `client_id` claim (or the configured client id when the claim is
  absent). The result is only a hint: `login` checks it against the list from
  `GET /environments` before using it.
- **The token helpers verify nothing.** They exist to show the email and to
  pre-select an environment; the API is what checks the token. Never base an
  authorization decision on them.
- **Delivery to `Wait` doesn't depend on how the browser is answered.** A
  redirect and the plain-text reply both go through `respond`, then the result
  is delivered. A wrong-state callback is redirected (`wrong-link`) or answered
  in plain text, and ignored.
- **The fallback is plain text on purpose.** It is served as `text/plain`
  with `nosniff`, so an `error_description` can never be rendered as markup.
- **`Wait` is meant to be called once** per `Listener`.

## Related layers

- `internal/session`: exchanges the code this package's listener receives
- `internal/cmd`: `login_browser.go` is the only caller; `auth.go`'s
  `browserRegion` decides whether `ForRegion`'s settings may be used with the
  address the user chose
