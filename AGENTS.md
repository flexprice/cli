---
layer: constitution
owns:
  - "**"
---

# Flexprice CLI — Constitution

> Invariants that must hold everywhere in this repo.
> Package-specific rules → the AGENTS.md in that package.

## Stack
Go 1.26 · cobra · kin-openapi · go-keyring · BurntSushi/toml · go-retryablehttp

## Directory map
| Package | Path | One-line rule |
|---|---|---|
| Client | `internal/client/` | The only package that makes a network call |
| Spec | `internal/spec/` | Loads the embedded OpenAPI doc, resolves commands, builds requests — never calls the network |
| Config | `internal/config/` | Profiles and credential precedence, no secrets |
| Auth | `internal/auth/` | Browser sign-in building blocks: PKCE, loopback listener, region table; no outbound calls |
| Session | `internal/session/` | Session token storage, renewal under a file lock, code exchange, logout; network only through `internal/client` |
| Keyring | `internal/keyring/` | Stores API keys and session tokens in the OS keychain, or an encrypted-file fallback |
| Output | `internal/output/` | Renders responses — the only package that writes to stdout |
| Cmd | `internal/cmd/` | The only package that imports cobra; wires the above together |

## Hard invariants

- No second way to make an HTTP request — everything goes through
  `client.Client.Do`.
- Never retry a non-idempotent method (POST/PATCH) on 5xx or a transport error.
- API-key profiles never send `x-environment-id`; session profiles always
  send the profile's current environment (discovery calls such as listing
  environments send none).
- Session profiles record their current environment, changed only by
  `flexprice switch`; there is no per-command environment flag. API-key
  profiles still carry no environment facts.
- OAuth tokens live only in the keychain and never appear in output, logs or
  `--debug`.
- `commands.yaml` is hand-curated. At runtime an unmapped operation still gets
  a derived name, never a startup failure; but every operation in the embedded
  spec must have a hand-picked name (`TestRegistry_EveryOperationHasAHandPickedName`),
  so a spec sync names new operations before it merges.
- Region list comes from the embedded spec's `servers[]`, never hardcoded.
  The OAuth sign-in server of each region is a fixed table in
  `internal/auth/regions.go`, keyed by the spec's region keys.
- Comments only where the logic or a constraint is genuinely non-obvious —
  no narration of straightforward code.
- No `Co-Authored-By`, no mention of Claude/Anthropic/AI assistance, anywhere
  in a commit or a comment.

## Where to look next

- [ARCHITECTURE.md](ARCHITECTURE.md) — narrative overview, request lifecycle
- [guides/](guides/) — how to do the two most common maintenance tasks
- The package you're working in has its own `AGENTS.md` — read it first
