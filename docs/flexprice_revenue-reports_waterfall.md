## flexprice revenue-reports waterfall

Get revenue waterfall

### Synopsis

Get revenue waterfall

POST /revenue_reports/waterfall

Fields you can set with flags:
  --as_of  [string]
  --currency  (required)  [string]
  --details  [boolean]
  --group_by  [string]
  --limit  [integer]
  --offset  [integer]
  --period_end  (required)  [string]
  --period_start  (required)  [string]

Nested fields — these cannot be set with flags:
  contract_ids  [array]
  customer_ids  [array]
  pob_ids  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice revenue-reports waterfall [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for waterfall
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

