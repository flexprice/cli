---
layer: session
owns:
  - "internal/session/**"
---

# Session Layer

> A browser login's OAuth session: where its tokens are stored, how they are
> renewed, and how a login's code becomes a session. Network only through
> `internal/client`.

## Purpose

Keeps the session alive for `internal/cmd`: stores the access and refresh
tokens, hands out a valid access token (renewing it under a cross-process lock
when it is within 60 seconds of expiry), exchanges the authorization code at
login, and ends the session at the sign-in server on logout.

## Key files
| File | Role |
|---|---|
| `store.go` | `Tokens`, `Save`, `Load`, `Delete`, `ErrNoSession`, `ErrIncompleteSession` |
| `session.go` | `Manager` (`Token`, `Renew`, `Logout`), `Exchange`, `ErrSessionEnded`, `renewTimeout` |
| `lock.go` | `acquireLock`, `DefaultLockDir`: the per-profile renewal lock |

## Storage

Two entries per session profile, so each stays under go-keyring's roughly
2.5 KB Windows limit: `<profile>.refresh` holds the refresh token and
`<profile>.access` holds `{"access_token", "expires_at"}`. Both the OS keychain
and the file backend store the same two entries. The refresh token is kept out
of `<profile>` so older CLI binaries, which read `<profile>` as an API key,
never send or print it; that entry belongs to API-key profiles only. `Delete`
removes the two session entries, treats one that is already gone as removed,
and never touches `<profile>`. `Load` needs both and fails
with `ErrNoSession` (an entry is missing: nothing stored, or a half-written
pair with the refresh token present and the access entry absent) or
`ErrIncompleteSession` (both present but unusable). A keychain read failure keeps its own error, so it is never mistaken
for an ended session.

## Renewing

```
Manager.Token(ctx)
  → Load; access token has >= 60s left? return it
  → renew: take <home>/.flexprice/locks/<profile>.lock
      → re-Load under the lock; a different, fresh access token means another
        process renewed: use it
      → POST {issuer}/oauth/token grant_type=refresh_token, client_id (20s limit)
      → Save the rotated tokens
Manager.Renew(ctx)   called after a 401: same path, but a token with time left
                     is replaced unless another process already replaced it
```

A refresh the server refuses (400, 401 or `invalid_grant`) deletes the stored
tokens, keeps the profile and returns `ErrSessionEnded` ("your session has
ended; run: flexprice login"), but only while the stored refresh token is still
the one that was spent. If it has changed, another command renewed meanwhile:
its fresh access token is adopted, or, when that renewal is still being
written, the error is "the session is being renewed by another command; try
again" and nothing is deleted. A network failure returns its own error and
keeps the tokens.

## Invariants (must hold)

- One renewal at a time per profile, across processes, so two commands never
  both spend the same refresh token.
- Every request goes through `client.New` and `Do`, including the token
  endpoint and logout. Form bodies are never dumped under `--debug`.
- Tokens are written only through `config.Store` (the keychain or the file
  backend), never to any other file. The lock file records a pid, a timestamp
  and a nonce, never a token.
- `Save` writes the refresh token first, then the access entry.

## Common pitfalls

- **A lock's age is the time since it was last touched.** Its holder
  refreshes the file's modification time every 5 seconds (`heartbeat`) for as
  long as it holds the lock, only while the file still holds its own content.
  So only a holder that stopped running leaves a lock untouched for 30 seconds
  (`lockStale`); a slow renewal never looks abandoned. Do not go back to the
  timestamp written inside the file, which never changes.
- **Two waiters can break the same stale lock.** A lock untouched for 30
  seconds is presumed abandoned, but if two waiters both see it as stale, the second
  could delete the fresh lock the first just created. Every removal of the lock
  therefore happens under a short-lived guard file (`<lock>.break`), and
  `breakStaleLock` re-checks the age once it holds the guard. The lock also
  carries a nonce: `releaseLock` removes it only while the file still holds
  this holder's content, because a holder that was suspended (a laptop asleep,
  say) can find its lock broken and replaced by another process. Do not
  simplify either to a
  plain `os.Remove`.
- **Ctrl-C during renewal must not lose the session.** Once the refresh POST
  may have reached the server, the old refresh token can already be rotated
  away, so the answer has to be saved. `renew` runs the POST on
  `context.WithoutCancel(ctx)` bounded by `renewTimeout` (20 seconds) instead
  of the caller's context. The caller's cancellation is checked before the POST
  and while waiting for the lock, not during it.
- **`Save` order matters: refresh token first.** If the second write fails, the
  new refresh token sits beside the old access token and still renews. Writing
  the access token first could leave a refresh token the server has already
  rotated away, which ends the session.
- **A worst-case renewal outlasts 30 seconds, which the heartbeat covers.** The
  keychain calls around the POST are each bounded at 8 seconds, so a holder can
  keep the lock for about 52 seconds; its heartbeat keeps the lock fresh
  throughout. `refused` and `releaseLock` still allow for a lock broken under a
  holder that was suspended: a refused refresh whose refresh token was already
  replaced in the store is treated as another command's renewal, not as a dead
  session.
- **The lock wait is 25 seconds**, longer than `renewTimeout`, so a waiter
  outlasts a renewal whose slow part is the server. The error names the lock
  file for the rare case of a leftover.
- **`Manager` must be used through a pointer** (it holds a mutex), and a
  `Manager` remembers the last access token it handed out so `Renew` can tell
  whether another process already replaced it.
- **Never write a token to `<profile>`.** Every CLI version reads that entry
  as the profile's API key, so an older binary would send a token there as
  `x-api-key` and print it masked in `whoami`. An earlier development build did
  keep the refresh token there; `flexprice logout` removes that entry too.

## Related layers

- `internal/client`: makes every request; its `TokenSource` interface is what
  `Manager` implements
- `internal/config`: `Store` and the `Profile` fields (`issuer`, `client_id`)
  that `Manager` is built from
- `internal/keyring`: `ErrNotFound`, which `Load` maps to `ErrNoSession`
- `internal/cmd`: `newSessionManager` builds a `Manager`; `login_browser.go`
  calls `Exchange`
