## flexprice commitments preview

Preview commitment

### Synopsis

Preview commitment

POST /commitments/preview

Fields you can set with flags:
  --binding  [boolean]
  --collection_method  [string]
  --end_date  [string]
  --idempotency_key  [string]
  --instalment_invoicing  [string]
  --invoice_description  [string]
  --invoice_label  [string]
  --measurement  (required)  [string]
  --name  (required)  [string]
  --priority  [integer]
  --start_date  (required)  [string]
  --subscription_id  [string]
  --type  (required)  [string]
  --value  [string]

Nested fields — these cannot be set with flags:
  active_windows  [array]
  billing_terms  [array]
  committed_price  [object]
  metadata  [object]
  overage_price  [object]
  scope  (required)  [object]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice commitments preview [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for preview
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

* [flexprice commitments](flexprice_commitments.md)	 - Minimum spend or usage a subscription commits to

