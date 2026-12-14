---
layer: cmd
owns:
  - "internal/cmd/**"
---

# Cmd Layer

> The only package that imports cobra. Wires every other package into the
> command tree the user actually runs.

## Purpose

Defines the root command, global flags, and every subcommand — both
hand-written (`login`, `switch`, `whoami`, `open`, ...) and spec-dispatched
(`customers list`, `invoices finalize`, ...).

## Key files
| File | Role |
|---|---|
| `root.go` | `Globals`, `NewRootCommand`, `bindGlobals`, `runtimeContext`, `newAPIClient`, `newDiscoveryClient`, `newSessionManager`, `endedSession` |
| `resource.go` | `addResourceCommands`, `newOperationCommand` — the spec-driven tree |
| `raw.go` | `addRawCommands` — `get`/`post`/`delete` escape hatch |
| `auth.go` | `login` (mode choice, API-key login), `logout`, `whoami` |
| `login_browser.go` | Browser login: sign-in, code exchange, environment choice, profile and session storage, rollback on failure |
| `switch.go` | `switch`: changes a session profile's current environment |
| `env.go` | `env list` |
| `config.go` | `config list`/`config use` |
| `init.go` | `init`, the guided first run; runs `login` |
| `misc.go` | `open`, `version` |
| `update.go` | `update`, `wantsUpdateNotice`, `printUpdateNotice` |

## Startup wiring order

```
NewRootCommand(version)
  → g := &Globals{}
  → bindGlobals(root.PersistentFlags(), g)
  → root.AddCommand(init, login, logout, whoami, switch, env, config, open, version, update)
  → addResourceCommands(root, registry, g, version)   spec-driven, one per operation
  → addRawCommands(root, g, version)                  get/post/delete
```

## Patterns to follow

- `*Globals` is created once per `NewRootCommand` call and threaded as a
  parameter to every constructor (`newXCommand(g *Globals, ...)`). **Never**
  make it a package-level variable — see Pitfalls.
- Every command that talks to the API calls `runtimeContext(g)` first and
  exactly once to resolve credentials — do not duplicate that resolution
  logic in a new command.
- Then it builds its client with `newAPIClient(g, rc, version)`, the one place
  stored credentials (the resolved profile, key or session) become a client.
  `VerifyKey` and browser login's own session client are the other places a
  client is built, each for a credential that is not stored yet, and
  `session.Manager` builds clients for the sign-in server. For an API key
  `newAPIClient` makes a plain key client. For
  a session it wires a `session.Manager` (wrapped in `endedSession`, which
  turns an ended or missing session into "your session has ended; run:
  flexprice login" with the auth exit code), the profile's environment, and
  the 403 and 401 hints. A command that uses stored credentials must not
  construct a `client.Options` with them itself.
- Listing a session's environments (`switch`, `env list`) uses
  `newDiscoveryClient`, which is `newAPIClient` without the environment
  header: `GET /environments` is not scoped to one. For an API key it is the
  same client. Browser login lists environments with its own session client
  (no environment set) because the new session is not stored yet.
- Whether browser login is offered is decided in `auth.go` (`browserRegion`,
  then `chooseLoginMode`). A custom `--base-url` rules it out unless it is the
  region's own address or the development override
  (`FLEXPRICE_AUTH_ISSUER` plus `FLEXPRICE_AUTH_CLIENT_ID`) is set, because the
  new bearer token would otherwise be sent to that address and saved for it.
- `login_browser.go` writes nothing to the keychain or the config until the
  user has answered the replace question and the environment is chosen, and a
  failure afterwards puts the profile's previous credentials back and ends the
  new session. Keep that order when touching it. A browser login writes only
  the session's entries and an API-key login only the key entry; the other
  kind's entries are removed only after config.toml is saved, so a failure
  always leaves the old credential working.
- A command that saves config.toml after a user-paced wait (browser login's
  browser and questions, `switch`'s picker) re-reads it just before applying
  its own change, so a profile changed in another terminal meanwhile is kept.
- Destructive actions (raw or spec-driven) confirm via `confirmAction`
  (`resource.go`), not a bespoke prompt — see Pitfalls below for why a
  second, disconnected confirmation path is exactly how this CLI shipped a
  real gap.
- Adding a new hand-written command: see
  [../../guides/adding-a-hand-written-command.md](../../guides/adding-a-hand-written-command.md).
- Adding or renaming a spec-driven command: see
  [../../guides/adding-a-command.md](../../guides/adding-a-command.md) — you
  are editing `commands.yaml`, not this package.

## Invariants (must hold)

- Destructive actions (`delete`, `void`, `terminate`, `cancel`, `archive`)
  always confirm before proceeding, unless `--force` or stdin is not a
  terminal — regardless of which profile is active. There is no
  environment-aware skip: no profile type or stored environment fact (a
  session profile's `environment_type`, a key profile's `--label`) may be used
  to skip a confirmation, because neither is a safe signal that the target is
  disposable (see `internal/config`'s `AGENTS.md`).
- Environment handling: a session profile's environment is chosen at login and
  changed only by `switch`, and there is no per-command environment flag. A key
  profile can't switch (it points at `flexprice login` or `config use`).
- Output rule for credentials: `whoami` for a session reads nothing from the
  keychain and prints only the email, environment and backend name. Tokens
  must never be printed, logged or put in an error message.

## Common pitfalls

- **A package-level `Globals` variable silently clobbers state between
  instances.** `pflag`'s `*Var` functions write each flag's default into the
  bound pointer at *registration* time, not at parse time — so constructing
  a second `NewRootCommand` in the same process (exactly what a
  table-driven or parallel test does) would overwrite the first instance's
  already-parsed values before it ever executed. This was caught by writing
  a test that constructs two roots and checking for exactly this, reverting
  to a package variable to confirm the test fails, then restoring the
  parameter-based design. If you ever see `var globals Globals` reappear at
  package scope in this file, that is a regression, not a refactor.
- **`collectUnknownFlags`'s manual parsing has one real, documented
  limitation.** A space-separated flag value that itself starts with `--`
  (e.g. `--name --looks-like-a-flag`) is silently dropped rather than
  erroring, because the parser cannot distinguish it from the next flag.
  `--key=value` form has no such limitation. This is narrow enough that it
  was left as documented behavior rather than fixed — do not "fix" it
  without checking whether the fix could instead break the common
  `--key=value` case.
- **The raw `get`/`post`/`delete` escape hatch used to bypass the
  destructive-action confirmation entirely — a real, shipped gap.**
  `raw.go`'s `delete` never called `confirm()`, had no `--force` flag, and
  never checked `term.IsTerminal`, so `flexprice delete <path>` fired
  immediately while `flexprice customers delete <id>` prompted for the same
  kind of action. Fixed by extracting `confirmAction`/`promptConfirm` out of
  `resource.go` so both files share one confirmation path. If you add a new
  raw or hand-written command that can delete/void/finalize/etc., route it
  through `confirmAction`, not a bespoke prompt.
- **`"finalize"` was missing from the `destructive` map — a real, shipped
  gap, not a hypothetical.** `finalizeInvoice` is tagged `x-scope: delete` by
  the backend's own spec, but the CLI never reads `x-scope` anywhere, so
  `flexprice invoices finalize <id>` executed with zero confirmation. Added
  to `destructive`. The `destructive` map is still hand-maintained and
  disconnected from the spec's own `x-scope` classification — if a future
  action verb (e.g. `remove`, `revoke`) is genuinely destructive, it will
  have the identical silent gap unless someone remembers to add it here.
  Driving this from `x-scope` directly would close that permanently but was
  judged out of scope for this fix.
- **`editSkeleton` used to break `--edit` for any editor configured with
  arguments — a real, shipped bug.** `EDITOR="code --wait"` (VS Code) or
  `EDITOR="subl -w"` (Sublime), both common, made `exec.Command` look for a
  single binary literally named with a space in it. `splitEditorCommand`
  now splits on whitespace via `strings.Fields` before exec — it does not
  handle quoted arguments (e.g. a path containing a space); that's a known,
  accepted limitation, not an oversight.

## Related layers

- `internal/spec` — `Registry`/`BuildRequest`/`Skeleton`, consumed by
  `resource.go`
- `internal/client` — `Client`, constructed fresh per command from
  `runtimeContext`'s resolved credentials
- `internal/output` — `Writer`, the last step of every command's `RunE`
