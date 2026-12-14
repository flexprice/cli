# Architecture

This document explains how the Flexprice CLI is put together, for anyone
contributing to `flexprice/cli` who has not read the design documents that
produced it. The decisions with real trade-offs behind them are recorded
separately as short ADRs in [`decisions/`](decisions/); this document is the
narrative that ties them together.

## Request lifecycle

Every command — whether hand-written (`login`, `events`) or generated from the
API spec (`customers list`, `invoices finalize`) — follows the same path:

```
 user input                registry              request builder
(flags, positional  ──▶  commands.yaml   ──▶   internal/spec.BuildRequest
 ID, --data, --edit)     internal/spec         (path/query/body assembly,
                         .Registry.Lookup        flag-vs-schema validation)
                                                         │
                                                         ▼
                                                 internal/client.Client.Do
                                                 (credentials, retry policy,
                                                  timeout, --debug redaction)
                                                         │
                                                         ▼
                                                internal/output.Writer.Render
                                                (table / json / yaml,
                                                 stdout for data, stderr
                                                 for everything else)
```

Every box in that diagram is one package with one job:

- **`internal/spec`** (`loader.go`, `registry.go`, `request.go`) turns the
  embedded OpenAPI document plus `commands.yaml` into a resolvable command
  tree, and turns one resolved command plus user input into an HTTP request.
  Nothing in this package makes a network call.
- **`internal/client`** (`client.go`, `errors.go`) is the only package that
  makes a network call.
- **`internal/output`** (`output.go`, `table.go`, `pad.go`) turns a raw JSON
  response into what the terminal or a script sees. It renders **response data
  only**: it knows nothing about progress, prompts or commentary, which is what
  keeps stdout clean for piping. `pad.go` holds the ANSI-aware column padding,
  shared with `env list` so `text/tabwriter` — which counts escape bytes as
  visible width — cannot creep back in.
- **`internal/ui`** owns every human-facing write: progress spinners, receipts,
  prompts, confirmations, empty states and the status footer, all on stderr. It
  decides **once** whether a human is watching — `--quiet`, stderr TTY,
  `TERM=dumb`, `--no-input` — so no call site has to.
- **`internal/style`** decides only what colour something is. It exposes a
  `Palette` value so each caller can gate colour on **its own stream**: table
  content on stdout, everything from `internal/ui` on stderr. Gating stderr on
  stdout's TTY-ness was a real bug — redirecting stdout stripped colour from a
  footer still going to a live terminal.
- **`internal/config`** and **`internal/keyring`** resolve *who* is making the
  request (profile, region, and an API key or a browser session) before
  `internal/client` is ever called.
- **`internal/auth`** holds the pure building blocks of browser sign-in: PKCE,
  the loopback listener that receives the redirect, and the per-region login
  settings. It makes no outbound call.
- **`internal/session`** keeps a browser login's OAuth session: token storage
  in the keychain, renewal under a file lock, the login's code exchange and
  logout. Its requests to the sign-in server go through `internal/client` too.
- **`internal/cmd`** is the only package that imports `cobra`. It wires the
  above together into the command tree cobra dispatches.

**`internal/exitcode`** does not sit in the request path above; it defines the
stable exit codes that `internal/client`'s errors carry out of the process (see
[Error and exit-code contract](#error-and-exit-code-contract) below).

The split between `internal/output` and `internal/ui` is the one worth
remembering: **stdout is a machine contract, stderr is a conversation.** If a
change would put a word on stdout that a script does not want to parse, it
belongs in `ui` instead.

## Why runtime dispatch, not code generation

The API has hundreds of callable operations (279 in the current spec).
Generating a Go file per command was considered and rejected: it means a build step nobody remembers
to run, generated code nobody reviews line-by-line, and a repository that grows
by hundreds of files for every new endpoint. Instead, the OpenAPI document is
embedded in the binary via `go:embed` (`spec/embed.go`) and parsed once per
invocation (`internal/spec.Load`, measured at 48–73ms for the current spec in
the implementation spike). The command tree cobra sees is built by walking the
parsed document against `commands.yaml` at startup, not by reading generated
source.

The corresponding cost is that command names cannot be derived automatically
from the spec, so `commands.yaml` is curated by hand rather than generated.

## Auth and profiles

There are two kinds of credential, and a profile has one of them.

- **An API key** belongs to exactly one environment. Nothing reachable by a key
  reveals which, so an API-key profile records no environment, and the client
  never sends `x-environment-id` with a key.
- **A browser session** is the OAuth session `flexprice login` keeps: an access
  token and a refresh token. It reaches every environment of the account, so
  the profile records the *current* environment and the client sends it as
  `X-Environment-ID` on every request. `flexprice switch` is the only thing
  that changes it; there is no per-command environment flag. The one exception
  is discovery: listing the environments (`GET /environments`) is sent with no
  environment header.

A session profile's `config.toml` entry has `auth = "session"` plus the issuer,
client id, email and current environment. The tokens are two keychain entries,
`<profile>.refresh` (refresh token) and `<profile>.access` (access token and
expiry), and never appear in output, logs or `--debug`. The entry `<profile>`
holds only an API key: every CLI version reads it as one, so an older binary on
the same machine never sends or prints a refresh token.

### Request lifecycle with a session

```
runtimeContext(g)                         internal/cmd/root.go
  → config.ResolveContext                 flag or FLEXPRICE_API_KEY wins; else the
                                          profile: session or key. A session is
                                          refused for any other base URL.
newAPIClient(g, rc, version)
  API key  → client.New{APIKey}
  session  → client.New{Session: session.Manager, EnvironmentID, hints}
client.Do
  → Session.Token(ctx)                    renews first if < 60s remain
  → send: Authorization: Bearer + X-Environment-ID
  → 401?  Session.Renew(ctx), send the same request once more
  → 403 with an environment message → "you no longer have access to
    environment X; run: flexprice switch"
```

### Renewing the session

`session.Manager.Token` reads the two keychain entries. If the access token has
at least 60 seconds left it is used as is. Otherwise `renew` runs:

1. Take the per-profile lock `~/.flexprice/locks/<profile>.lock`. It is created
   exclusively and records a pid, a timestamp and a nonce. While it holds the
   lock, the command refreshes the file's modification time every 5 seconds, so
   a slow renewal (a keychain prompt, a slow server) keeps it. A lock untouched
   for 30 seconds belongs to a command that stopped running; it is broken under
   a short-lived guard file so two waiters cannot both break it. A waiter polls
   for up to 25 seconds.
2. Re-read the stored tokens. If they hold a different, fresh access token,
   another process already renewed: use it and spend nothing.
3. Otherwise `POST {issuer}/oauth/token` with `grant_type=refresh_token`, the
   refresh token and the client id, through `internal/client`. This call is not
   cancelled with the command (Ctrl-C), because once the server may have rotated
   the refresh token its answer must be saved.
4. Save the rotated refresh token first, then the access token, and release the
   lock (only if it still holds this process's nonce).

If the server refuses the refresh token, the stored tokens are deleted (profile
kept) and the command fails with `your session has ended; run: flexprice login`,
but only if the stored refresh token is still the one that was spent. If it has
changed, another command renewed in the meantime (one of the two had its lock
broken as stale): its fresh access token is adopted, or, if that renewal is
still being written, the command fails with a "try again" error and the tokens
are left alone. A network failure is reported as such and the tokens are kept.

### The 401 renew-and-replay

When the API answers 401 to a session request, `Do` calls `Session.Renew` and
sends the request once more. A 401 means the request was not processed, so the
replay is safe for every method, POST and PATCH included (unlike the 5xx retry,
which never applies to them). `Renew` skips the refresh when another process has
already replaced the access token this client sent. A second 401 ends the
command with the same "your session has ended" message.

### Login sequence

```
flexprice login
  → region (flag or prompt)
  → the mode, checked in this order (chooseLoginMode):
      1. --api-key -                       → key prompt (no echo, or one stdin line)
      2. --api-key <key>                   → key flow with that key
      3. no terminal                       → error naming --api-key
      4. no browser login: no OAuth client
         id for the region, or a custom
         --base-url                        → key prompt (needs a terminal or
                                             stdin; says why browser login is off)
      5. SSH session                       → error naming --api-key
      6. otherwise                         → browser login, below
    A custom --base-url qualifies for browser login only when it is the
    region's own address (or the development override is set): the session
    would otherwise be sent to, and saved for, an address that isn't its own.
  → auth: PKCE verifier + state, listener on 127.0.0.1, open
    {issuer}/oauth/authorize (waits up to 5 minutes; Ctrl-C cancels)
  → browser: sign in, consent, choose an environment; redirect to the listener
  → auth.CodeFromQuery checks state, yields the code and an optional
    environment_id; the listener then sends the browser to the portal's
    /cli/authorized page (region ConsoleURL), or answers in plain text if none

  → session.Exchange: POST {issuer}/oauth/token (code + verifier)
  → GET /environments with the new session (no environment header)
  → environment: the callback's environment_id, else the token's
    user_metadata.mcp_environments, whichever is listed first; else the only
    one; else a picker
  → an existing profile of that name: same account, region and address is a
    silent refresh; anything else asks before replacing it
  → re-read config.toml, so a change made elsewhere during the wait is kept
  → save the two keychain entries, then the profile in config.toml
    (the new profile becomes the default), then remove a replaced API key's
    entry
```

Nothing is stored before the replace question is answered. If saving fails after
sign-in, the profile's previous credentials are restored and the new session is
ended at the sign-in server. A replaced API key is not touched until the session
profile is saved, so a failed login leaves it working. The top-level `environment_id` claim is never read:
a token carrying it would be bound to that environment by the API, which would
defeat `flexprice switch`.

## Error and exit-code contract

`internal/client.NewAPIError` (`errors.go`) normalizes three response shapes
this API actually returns — a structured `{code, message, http_status_code,
details}` envelope, a bare `{"error": "Unauthorized"}` string from the auth
middleware, and non-JSON bodies from anything sitting in front of the API — into
one `*APIError` type with a stable `ExitCode()` (`internal/exitcode`). Every
command that fails exits with one of those codes; scripts can depend on them
never changing meaning.

## Where to look next

- [`decisions/`](decisions/) — why, for the five decisions with real
  trade-offs behind them.
- [`guides/`](guides/) — walkthroughs for the two most common maintenance
  tasks.
- [`README.md`](README.md) — how to install and use the CLI as a consumer.
