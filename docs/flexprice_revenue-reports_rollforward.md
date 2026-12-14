## flexprice revenue-reports rollforward

Get revenue rollforward

### Synopsis

Get revenue rollforward

POST /revenue_reports/rollforward

Fields you can set with flags:
  --currency  (required)  [string]
  --limit  [integer]
  --offset  [integer]
  --period_end  [string]
  --period_start  (required)  [string]
  --posted_by  [string]

Nested fields — these cannot be set with flags:
  accounts  [array]
  contract_ids  [array]
  customer_ids  [array]
  group_by  [array]
  pob_ids  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice revenue-reports rollforward [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for rollforward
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

* [flexprice revenue-reports](flexprice_revenue-reports.md)	 - Revenue waterfall and rollforward reports

