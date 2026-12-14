## flexprice self-billing checkout

Start self-billing checkout

### Synopsis

Start self-billing checkout

POST /portal/billing/checkout

Fields you can set with flags:
  --address_city  (required)  [string]
  --address_country  (required)  [string]
  --address_line1  (required)  [string]
  --address_line2  [string]
  --address_postal_code  (required)  [string]
  --address_state  [string]
  --email  (required)  [string]
  --name  (required)  [string]
  --plan_id  [string]
  --tax_id  [string]


```
flexprice self-billing checkout [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for checkout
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

* [flexprice self-billing](flexprice_self-billing.md)	 - Your own Flexprice plan, checkout and billing portal

