## flexprice analytics run-report

Run a financial report

### Synopsis

Run a financial report

POST /analytics/reports/{key}/query

Fields you can set with flags:
  --compare  [string]
  --currency  [string]
  --grain  [string]
  --limit  [integer]
  --offset  [integer]
  --range  (required)  [string]
  --shape  (required)  [string]

Nested fields — these cannot be set with flags:
  dimensions  [array]
  filters  [array]
  sort  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice analytics run-report [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for run-report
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

* [flexprice analytics](flexprice_analytics.md)	 - Revenue analytics, financial reports and ad-hoc queries

