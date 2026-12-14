## flexprice collection-reminders bulk-update

Update reminders in bulk

### Synopsis

Update reminders in bulk

PUT /collections/reminders/bulk-update

Fields you can set with flags:
  --body  [string]
  --expected_body  [string]
  --expected_subject  [string]
  --status  [string]
  --status_reason  [string]
  --subject  [string]
  --tone  [string]

Nested fields — these cannot be set with flags:
  invoice_ids  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice collection-reminders bulk-update [flags]
```

### Options

```
      --data string   request body: @file.json, - for stdin, or a JSON literal
      --edit          open $EDITOR with a pre-filled request body
      --force         skip the confirmation prompt on destructive actions
  -h, --help          help for bulk-update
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

* [flexprice collection-reminders](flexprice_collection-reminders.md)	 - Payment reminders for overdue invoices

