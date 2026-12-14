## flexprice billing-entities update

Update a billing entity

### Synopsis

Update a billing entity

PUT /billing-entities/{id}

Fields you can set with flags:
  --invoice_number_prefix  [string]
  --name  [string]

Nested fields — these cannot be set with flags:
  billing_details  [object]
  metadata  [object]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice billing-entities update [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for update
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

* [flexprice billing-entities](flexprice_billing-entities.md)	 - Legal entities your invoices are issued under

