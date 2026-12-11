## flexprice entitlements create

Create entitlement

### Synopsis

Create entitlement

POST /entitlements

Fields you can set with flags:
  --aggregation_mode  [string]
  --end_date  [string]
  --entity_id  [string]
  --entity_type  [string]
  --feature_id  [string]
  --feature_type  [string]
  --grant_allocation_behavior  [string]
  --grant_duration_unit  [string]
  --grant_duration_value  [integer]
  --grant_measure  [string]
  --grant_quota  [string]
  --grant_unlimited  [boolean]
  --is_enabled  [boolean]
  --is_soft_limit  [boolean]
  --parent_entitlement_id  [string]
  --plan_id  [string]
  --start_date  [string]
  --static_value  [string]
  --usage_limit  [integer]
  --usage_reset_period  [string]

Nested fields — these cannot be set with flags:
  config_value  [object]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice entitlements create [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for create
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

* [flexprice entitlements](flexprice_entitlements.md)	 - What a customer's plan grants them access to

