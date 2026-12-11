## flexprice checkout list

Query checkout sessions

### Synopsis

Query checkout sessions

POST /checkout/sessions/search

Fields you can set with flags:
  --expand  [string]
  --expires_at_gt  [string]
  --expires_at_lt  [string]
  --limit  [integer]
  --offset  [integer]
  --order  [string]
  --sort  [string]
  --status  [string]

Nested fields — these cannot be set with flags:
  actions  [array]
  checkout_invoice_ids  [array]
  checkout_payment_ids  [array]
  checkout_statuses  [array]
  configuration  [object]
  customer_ids  [array]
  payment_providers  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice checkout list [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for list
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

* [flexprice checkout](flexprice_checkout.md)	 - Hosted checkout sessions

