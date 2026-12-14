## flexprice analytics revenue

Query revenue analytics

### Synopsis

Query revenue analytics

POST /analytics/revenue

Fields you can set with flags:
  --allocation_policy  [string]
  --currency  [string]
  --end_time  [string]
  --granularity  [string]
  --include_adjustments  [boolean]
  --start_time  (required)  [string]
  --status  [string]

Nested fields — these cannot be set with flags:
  customer_ids  [array]
  group_by  [array]
  meter_ids  [array]
  price_ids  [array]
  subscription_ids  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice analytics revenue [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for revenue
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

