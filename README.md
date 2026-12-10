# Flexprice CLI

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/flexprice/cli)](https://github.com/flexprice/cli/releases)
[![CI](https://github.com/flexprice/cli/actions/workflows/ci.yml/badge.svg)](https://github.com/flexprice/cli/actions/workflows/ci.yml)

Usage-based billing from your terminal. Send events, inspect how they were
metered, and drive the Flexprice API without leaving the command line.

**With the CLI, you can:**

- Send usage events and inspect how they were metered
- Manage customers, subscriptions, invoices, and every other billing resource without leaving the terminal
- Script against a stable JSON output contract and documented exit codes
- Reach any API endpoint through the `get`/`post`/`delete` escape hatch, even ones without a named command

    curl -fsSL https://cli.flexprice.io | sh
    flexprice init

## Install

**Install script (macOS, Linux)**

    curl -fsSL https://cli.flexprice.io | sh

Two environment variables tune it:

    FLEXPRICE_VERSION=v1.0.1 sh install.sh           # pin a release instead of latest
    FLEXPRICE_INSTALL_DIR=~/bin sh install.sh        # choose the install directory

**Download a release (macOS, Linux, Windows)**

Grab the archive for your platform from the [latest release](https://github.com/flexprice/cli/releases/latest),
extract it, and put the `flexprice` binary on your `PATH`. This is the route
for Windows, which the install script doesn't cover.

**Go**

    go install github.com/flexprice/cli/cmd/flexprice@latest

`go install` places the binary in `$(go env GOPATH)/bin` (commonly
`~/go/bin`) — if that directory isn't on your `PATH`, the install succeeds
silently but `flexprice` comes back "command not found" afterward. Check
and fix it with:

    echo $PATH | tr ':' '\n' | grep "$(go env GOPATH)/bin"   # prints nothing if missing
    echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshrc   # or ~/.bashrc
    source ~/.zshrc

**Upgrading:** the CLI checks GitHub once a day and prints a notice when a
newer release exists. Run `flexprice update` to replace the binary in place
(`--check` only reports). Set `FLEXPRICE_NO_UPDATE=1` to silence the notice.
On Windows, download the release by hand or re-run `go install`. Your config
and stored keys are untouched either way.

## Quickstart

`flexprice init` walks you through picking a data region and signing in. It
opens your browser, you approve the sign-in, and the CLI keeps the session in
your OS keychain (or an encrypted file when no keychain is available). There is
no key to copy. Browser login is being turned on region by region: until it is
on for your region, `login` (and so `init`) asks for an API key there. If
browser login isn't available for your setup, the
[Authentication](#authentication) section covers signing in with an API key.

    $ flexprice init
    ███████╗██╗     ███████╗██╗  ██╗██████╗ ██████╗ ██╗ ██████╗███████╗
    ██╔════╝██║     ██╔════╝╚██╗██╔╝██╔══██╗██╔══██╗██║██╔════╝██╔════╝
    █████╗  ██║     █████╗   ╚███╔╝ ██████╔╝██████╔╝██║██║     █████╗
    ██╔══╝  ██║     ██╔══╝   ██╔██╗ ██╔═══╝ ██╔══██╗██║██║     ██╔══╝
    ██║     ███████╗███████╗██╔╝ ██╗██║     ██║  ██║██║╚██████╗███████╗
    ╚═╝     ╚══════╝╚══════╝╚═╝  ╚═╝╚═╝     ╚═╝  ╚═╝╚═╝ ╚═════╝╚══════╝
    Usage-based billing from your terminal

    Welcome to Flexprice — let's get you set up.
    Sign in to Flexprice and pick an environment; you can switch later with flexprice switch.

    ? Data region
      > us      https://us.api.flexprice.io/v1
        in      https://api.cloud.flexprice.io/v1

    Opening your browser to sign in…
      If it didn't open, visit: https://…
    ✓ Signed in as you@example.com
    ✓ Using environment Production

    Here's what to try first:
      flexprice whoami            confirm what you are pointed at
      flexprice resources         see everything you can act on
      flexprice customers list    try a read
      flexprice env list          see your other environments

The region menu is arrow-key driven. The wordmark drops to a compact form on
narrow terminals, and everything above is written to stderr, so it never
pollutes piped output. In CI there is nothing to sign in to: see
[Authentication](#authentication).

Confirm what you're pointed at:

    $ flexprice whoami
    Profile:      us
    Signed in as: you@example.com
    Region:       us
    Environment:  Production (production)
    Base URL:     https://us.api.flexprice.io/v1
    Credentials:  OAuth

See everything you can act on:

    $ flexprice resources
    addons                       create, delete, list, lookup, retrieve, update
    alert-settings               create, delete, list, retrieve, update
    alerts                       list
    checkout                     create, delete, retrieve
    costs                        active, analytics, analytics-v2, create, delete, list, retrieve, update
    coupon-associations          list, retrieve
    coupons                      create, delete, list, lookup, retrieve, update
    credit-grants                create, delete, for-addon, for-plan, retrieve, update
    credit-notes                 create, finalize, retrieve, void
    customers                    by-external-id, create, delete, entitlements, entitlements-by-external-id, list, retrieve, subscriptions, upcoming-grants, update, usage
    ... and 24 more

## Commands at a glance

197 commands across 34 resources are resolved at startup from the embedded
OpenAPI spec. Nothing below is committed generated code (see
[ARCHITECTURE.md](ARCHITECTURE.md)). A handful of commands don't map to a
single API operation and are hand-written instead:

| Command | What it does |
|---|---|
| `flexprice init` | Guided first-run setup (runs `login`) |
| `flexprice login` / `flexprice logout` | Sign in through your browser (or store an API key) / remove a stored profile |
| `flexprice switch [environment]` | Change the environment a browser login works in |
| `flexprice whoami` | Show the active profile, region, environment and credential type |
| `flexprice env list` | List environments in your account |
| `flexprice config list` / `flexprice config use <profile>` | Manage stored profiles |
| `flexprice resources` | List every resource and its actions |
| `flexprice <resource> <action>` | The generated surface, e.g. `customers list`, `invoices finalize` |
| `flexprice get` / `post` / `delete <path>` | Raw HTTP escape hatch for anything not covered by a resource command |
| `flexprice open dashboard` / `flexprice open webhooks` | Open the web dashboard or webhook portal |
| `flexprice version` | Print the CLI version and embedded spec build |

## What you can do

Every resource in the API is a top-level command, grouped by action:

    flexprice customers list
    flexprice customers retrieve cust_01K...
    flexprice customers create --external_id=acme --email=billing@acme.com
    flexprice invoices finalize inv_01K...
    flexprice subscriptions cancel sub_01K...

For a request body too deep to express as flags (creating a subscription, for
example), open it in your editor with the required fields pre-filled:

    flexprice subscriptions create --edit

or supply it directly:

    flexprice subscriptions create --data @subscription.json

`subscriptions create --help` shows exactly which fields flags can reach and
which cannot:

    Fields you can set with flags:
      --billing_period  (required)  [string]
      --currency  (required)  [string]
      --plan_id  (required)  [string]
      ... (23 more optional fields)

    Nested fields — these cannot be set with flags:
      addons  [array]
      line_items  [array]
      phases  [array]
      ... (10 more)

    Use --edit to fill in a pre-built request body, or --data @file.json.

Destructive actions (`delete`, `void`, `cancel`, `terminate`, `archive`,
`finalize`) ask for confirmation with an arrow-key prompt; `--force` skips it.
Off a terminal, the command **refuses** rather than proceeding (see
[Running non-interactively](#running-non-interactively)).

Reads show a spinner while the request is in flight, and table output carries a
footer naming which profile and region actually served it. That's the fastest
way to catch "am I pointed where I think I am":

    $ flexprice customers list
    ID                NAME          STATUS    CREATED_AT
    cust_01J8XABCDEF  Ada Lovelace  active    2026-01-02
    cust_02           Grace Hopper  archived  2026-03-14

    profile: us · region: us · environment: Production · v1.0.0

With an API-key profile the footer shows the profile, region and any `--label`
you set; the CLI can't tell which environment a key belongs to.

A write confirms what it did, so you never have to infer success from a table:

    $ flexprice customers create --external_id=acme --email=billing@acme.com
    ✓ Created customer cust_01J8XGHIJKL

An empty list points at the next step rather than saying nothing useful:

    $ flexprice customers list
    No customers yet.
      Create one with: flexprice customers create

The footer, receipt and empty-state lines all go to stderr, so none of them
appear in piped or redirected output.

Anything not covered by a named command is reachable through the raw escape
hatch:

    flexprice get /customers/cust_01K...
    flexprice post /events --data @event.json

## Authentication

### Browser login (default)

`flexprice login` (and `flexprice init`, which runs it) signs you in through
your browser:

    $ flexprice login
    ? Data region
      > us      https://us.api.flexprice.io/v1
        in      https://api.cloud.flexprice.io/v1

    Opening your browser to sign in…
      If it didn't open, visit: https://…
    ✓ Signed in as you@example.com
    ✓ Using environment Production

The CLI keeps your session (an access token and a refresh token) in the OS
keychain, or in an encrypted file when none is available, and renews it
automatically. `config.toml` only holds non-secret facts (region, your email
and your current environment); the tokens never go there. The profile is named
after the region (`us`, `in`); `--profile-name` overrides that. Signing in
again to the same account, region and address replaces the profile silently
(it is a refresh); any other existing profile of that name is only replaced
after you confirm. `login --api-key` over an existing profile replaces it
without asking and prints `Replacing ...` (a browser session it replaces is
ended at the sign-in server).

A session reaches every environment of your account, so there is one sign-in
and no key per environment. Login picks the environment you chose in the
browser (or asks, when there are several), and `flexprice switch` changes it
without opening the browser:

    $ flexprice switch
    ? Environment
      > Production (production) (current)
        Sandbox (development)
    ✓ Now using Sandbox

    $ flexprice switch Sandbox        # by name or id, for scripts

There is no per-command environment flag: the profile's current environment is
what every command uses. `flexprice env list` shows the environments of your
account and marks the current one:

    $ flexprice env list
    ENVIRONMENT  TYPE         ID           CURRENT
    Production   production   env_01J8...  *
    Sandbox      development  env_01J9...

`flexprice whoami` shows who you are signed in as and the current environment,
and `flexprice logout` ends the session at the sign-in server and removes the
profile and its tokens from this machine. If the server can't be reached, it
still removes them locally and tells you so.

A few things to know about sessions:

- **Wider reach than a key.** The session can act in every environment of the
  account, not just one.
- **Audit logs.** The API sees CLI requests made with a session the same way it
  sees dashboard requests, so audit logs show them as dashboard actions.
- **Ended sessions.** If the sign-in server refuses to renew the session (for
  example after it was revoked), commands stop with
  `your session has ended; run: flexprice login`. Tokens are never printed,
  logged or shown by `--debug`.
- **Rollout.** Browser login appears region by region. Until it is enabled for
  your region, `flexprice login` says so and, on an interactive terminal, asks
  for an API key instead. Without a terminal it stops and names `--api-key`.

### API keys

An API key belongs to exactly one environment, so a key profile has no
environment to switch and `flexprice switch` explains that. Use a key where a
browser isn't an option:

    flexprice login --api-key sk_...         # verify and store a key
    flexprice login --api-key -              # type it without echo, or pipe it in
    echo "$KEY" | flexprice login --api-key - --region us

`--api-key -` keeps the key out of your shell history and the process list. It
is only understood by `login`; any other command refuses it.

Use an API key when:

- **You use SAML SSO.** Browser login doesn't support SAML SSO accounts.
- **You are self-hosted, or use a custom `--base-url`.** A browser session
  belongs to its region's own API address, so with a custom `--base-url`
  (even together with `--region`) `login` never opens the browser: it says
  "Browser login isn't available with a custom --base-url" and, on an
  interactive terminal, asks for an API key.
- **You are on a remote machine over SSH.** In a region where browser login
  is available, it needs a browser on the machine you type on, so over SSH
  `login` stops and names `--api-key`. Where it isn't available yet, `login`
  asks for the key as it does anywhere else.
- **You have no terminal**, such as a script. `login` without `--api-key`
  needs one.

Keys keep working per profile:

    flexprice login --api-key sk_... --profile-name production --label "production"
    flexprice config list                    # see every stored profile
    flexprice config use production          # change the default profile
    flexprice -p production customers list   # use one for a single command
    flexprice logout -p production           # remove a profile and its key

`flexprice env list` shows every environment in your account, but for a key
profile the CLI cannot tell you which one the key belongs to: the API does not
expose that.

### CI

In CI there is nothing to sign in to. Set the key and the region and run any
command:

    export FLEXPRICE_API_KEY=sk_...
    flexprice customers list --region us

`FLEXPRICE_API_KEY` and `--api-key` take precedence over any stored profile,
including a browser session. A key alone doesn't identify a region, so pass
`--region` (or `--base-url`). A browser session, by contrast, only ever goes to
its own profile's address: pointing it elsewhere with `--region` or
`--base-url` is refused. For another known region the message names
`flexprice login --region <other>` and `--api-key`; for any other address it
says to pass `--api-key` to call that address.

## Output & scripting

    flexprice customers list --output json > customers.json

Data always goes to stdout; progress messages, warnings, and footers always go
to stderr, so redirecting stdout never mixes the two. Exit codes are stable
and safe to script against:

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Generic failure |
| 2 | Usage error |
| 3 | Authentication failure |
| 4 | Not found |
| 5 | Rate limited |
| 130 | Interrupted (Ctrl-C) |

### Running non-interactively

The CLI adapts to whether a human is watching. Progress animation is suppressed
automatically when stderr is not a terminal, when `TERM=dumb`, and under
`--quiet`, so CI logs stay clean without any flag. Colour additionally respects
`NO_COLOR` and `--no-color`.

| Flag | Effect |
|---|---|
| `--quiet` | Suppress progress and commentary. Results and errors still print. |
| `--no-color` | Disable colour. Status icons (`✓ ✗ ⚠`) remain. |
| `--no-input` | Never prompt. Fail with a message naming the flag to pass instead. |
| `--force` | Skip the confirmation on destructive commands. |

Destructive commands (`delete`, `void`, `cancel`, `terminate`, `archive`,
`finalize`) confirm before acting. In a script, pass `--force` to proceed:

    flexprice customers delete cust_123 --force

Without it, a non-interactive run **fails rather than proceeding**: the CLI
will not destroy something because nobody could be asked.

## Configuration

Non-secret settings live in `~/.flexprice/config.toml`; API keys and browser
session tokens live in your OS keychain (or an encrypted file fallback where no
keychain is available). `FLEXPRICE_API_KEY` and `--api-key` override the stored
credential for a single invocation or for CI.

## Full command reference

    flexprice <resource> --help

lists every action for a resource; a generated reference for every command is
published at https://docs.flexprice.io/docs/cli/overview.

## For maintainers

This CLI dispatches commands at runtime from an embedded OpenAPI spec rather
than generating Go source per command; [ARCHITECTURE.md](ARCHITECTURE.md)
walks through the request lifecycle end to end. The two most common
maintenance tasks (adding a generated command and adding a hand-written one)
are walked through in [guides/](guides/).

Build and test locally with the standard Go toolchain, or via `make`.
`make help` lists every target (build, test, lint, docs, smoke/e2e suites,
release):

    go build ./...
    go test -race ./...
    make check   # build, vet, test, lint, same as CI

## Contributing

Pull requests and issues are welcome directly against this repository. See
[CONTRIBUTING.md](CONTRIBUTING.md) for dev setup, testing, and linting, and
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community standards.

## License

Apache-2.0. See [LICENSE](LICENSE).
