---
layer: config
owns:
  - "internal/config/**"
---

# Config Layer

> Profiles and credential precedence. Holds no secrets: API keys and session
> tokens live in `internal/keyring`, behind the `Store` interface.

## Purpose

Loads and saves `~/.flexprice/config.toml`, and resolves which credentials a
given invocation should use: an API key, or a browser session.

## Profiles

An API-key profile has `region`, `base_url`, `label` and `key_ref`, and no
environment facts.

A session profile (from browser login) adds, all omitted from the file when
empty so key profiles are written exactly as before:

| Field | Meaning |
|---|---|
| `auth` | `"session"`; absent means an API-key profile, so older files load unchanged. `Profile.IsSession()` |
| `issuer`, `client_id` | The sign-in server and OAuth app the session came from |
| `user_email` | Shown by `whoami` |
| `environment_id`, `environment_name`, `environment_type` | The current environment, sent as `X-Environment-ID`; changed only by `flexprice switch` (and chosen at login) |

The tokens are never in this file. They are two keychain entries per profile
(`<profile>.refresh` and `<profile>.access`), managed by `internal/session`.
The entry `<profile>` is an API-key profile's key and nothing else.

## Key files
| File | Role |
|---|---|
| `config.go` | `Config`, `Profile`, `IsSession`, `Load`, `Save`, `Resolve`, `ProfileName` |
| `resolve.go` | `ResolveContext`, `Overrides`, `RuntimeContext`, `Store`, the precedence chain |

## Credential precedence

```
ResolveContext(cfg, store, overrides)
  base URL: --base-url, else --region, else the profile's own
  1. --api-key flag / FLEXPRICE_API_KEY env  → an API key, wins outright,
                                               even over a session profile
  2. profile with auth = "session"            → RuntimeContext.Session = true
  3. named or default profile's key           → looked up in the keyring
  4. nothing resolvable                       → clear error naming the fix
```

Two guards sit on top of the chain:

- **Base-URL guard.** A session is only ever sent to its own profile's base
  URL. If `--base-url` or `--region` resolves elsewhere while the credential
  is a session, `ResolveContext` refuses. When the address is another known
  region the message is "this profile's session is for <region>; run
  flexprice login --region <other>, or pass --api-key"; for any other address
  it is "this profile's session is for <region>; pass --api-key to call
  <url>". A key
  from `--api-key` or `FLEXPRICE_API_KEY` may go to any base URL. A session
  profile with no base URL is refused too.
- **`--api-key -` refusal.** `-` means "read the key from stdin" and is only
  understood by `flexprice login`. Anywhere else (including as
  `FLEXPRICE_API_KEY`) it is refused with a usage error rather than sent as
  the key.

## Patterns to follow

- An API-key profile has no environment name and no live/test flag. This is
  deliberate, not an oversight: no endpoint reveals which environment a key
  belongs to, so either would be a guess. Don't add one to key profiles.
  Session profiles do record their environment, because the user chose it and
  `flexprice switch` is the only thing that changes it.
- Every error path in `resolve.go` must be checked for API-key leakage
  before merging a change. No `fmt.Errorf` may interpolate the key value, and
  `ResolveContext` never reads a session's tokens at all: it only reports that
  a session is the credential.

## Invariants (must hold)

- `Save` writes atomically: temp file in the same directory, then
  `os.Rename`. Never revert this to `O_TRUNC` — a crash mid-write must not
  destroy the user's existing profiles.
- File and directory permissions are `0600`/`0700`, set explicitly even
  though they are typically no-ops under a normal umask (see Pitfalls).

## Common pitfalls

- **The `Chmod` calls that "harden" permissions after `MkdirAll`/`OpenFile`
  are provably no-ops under any realistic umask.** `MkdirAll(0o700)` and
  `OpenFile(..., 0o600)` already request modes with no group/other bits, and
  umask only clears bits — it cannot add them back. This was verified by
  removing the `Chmod` calls and confirming the permissions test still
  passed under umask `022` and umask `000`. They are kept anyway as defense
  against the requested mode being loosened later, not because they
  currently do anything. Do not read their presence as evidence that
  something would otherwise go wrong today.
- **`toml.Unmarshal` merges into an existing map rather than replacing it.**
  `Load` is safe today because it always starts from a fresh empty
  `Profiles` map, but if a future change reuses a non-empty `*Config` across
  calls, stale profiles would silently survive a `Load` that no longer
  mentions them.
- **`ResolveContext` discards `cfg.Resolve`'s real error — a real, currently
  unfixed gap.** `profileErr` (`resolve.go:45`) is checked only for `== nil`
  to decide whether to populate `rc.Profile`; the error itself, which names
  *why* resolution failed (e.g. `--profile staging` naming a profile that
  does not exist), is thrown away. The caller falls through to whatever
  generic error the missing `BaseURL`/`APIKey` produces later — a user who
  mistyped `--profile` sees "not authenticated — run: flexprice init"
  instead of "unknown profile \"staging\"", which sends them toward the
  wrong fix. Not fixed as of this writing — if you touch this function,
  surface `profileErr` directly when `o.Profile` was explicitly set (the
  default-profile-missing case can stay silent, since falling through to no
  credentials is already correct behavior there).
- **`store.Get`'s real error is discarded in favor of a generic message —
  also unfixed.** `resolve.go:69-71` replaces whatever `store.Get` actually
  returned with a flat "no stored key for profile" message, so a genuine
  keyring backend failure (e.g. the OS keychain timing out per
  `internal/keyring`'s `keychainOpTimeout`) is indistinguishable from a
  profile that legitimately never had a key stored. If you are debugging a
  "no stored key" report that doesn't reproduce with a fresh login, suspect
  this — the underlying error is not logged or wrapped anywhere.
- **`Load`/`Save` have no file locking — two concurrent CLI invocations can
  race.** Nothing in this package takes an OS-level lock on
  `config.toml`; `Save`'s atomic temp-file-plus-rename (see Invariants)
  protects against a *corrupt* file but not against one process's `login`
  and another's `config use` racing to write the same path, where the
  loser's changes are silently lost rather than merged or rejected. Not
  fixed as of this writing — narrow in practice (the CLI is normally run
  interactively, one invocation at a time), but real for scripted/parallel
  usage. A fix would need an flock-style advisory lock around the
  read-modify-write in both `Save` callers, not just atomic replacement.

## Related layers

- `internal/keyring` — where the credential a `Profile.KeyRef` points to
  actually lives, and where a session's two entries live
- `internal/session`: stores and renews the tokens of a session profile
- `internal/cmd` — `runtimeContext` in `root.go` is the only caller of
  `ResolveContext`
