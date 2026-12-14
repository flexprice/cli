## flexprice login

Store credentials for a region and environment

### Synopsis

Signs you in through your browser and keeps the session in your OS keychain.
The session reaches every environment of your account; login picks one, and
flexprice switch changes it.

Pass --api-key <key> to store an API key instead, or --api-key - to type it
without echo or pipe it in. An API key belongs to exactly one environment.
Use an API key over SSH and in regions where browser login isn't available yet.

```
flexprice login [flags]
```

### Options

```
  -h, --help                  help for login
      --label string          free-text note shown by config list and the footer, e.g. "sandbox"
      --profile-name string   name for the stored profile (default: the region for browser login, "default" for an API key)
```

### Options inherited from parent commands

```
      --all               page through every record (prints the last page; use --output json with --limit for bulk export)
      --api-key string    API key (CI use; prefer flexprice login)
      --base-url string   override the API base URL
      --columns strings   columns to show in table output
      --debug             dump requests and responses, secrets redacted
      --limit int         maximum records to return (default 20)
      --no-color          disable coloured output
      --no-input          never prompt; fail instead of asking
      --output string     output format: table, json, yaml (default "table")
  -p, --profile string    profile to use for this command
      --quiet             suppress progress output
      --region string     region key, e.g. us or in
```

### SEE ALSO

* [flexprice](flexprice.md)	 - Flexprice CLI — usage-based billing from your terminal

