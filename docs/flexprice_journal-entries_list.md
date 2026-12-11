## flexprice journal-entries list

Query journal entries

### Synopsis

Query journal entries

POST /journal_entries/search

Fields you can set with flags:
  --end_time  [string]
  --expand  [string]
  --limit  [integer]
  --offset  [integer]
  --order  [string]
  --source_entity_type  [string]
  --start_time  [string]
  --status  [string]

Nested fields — these cannot be set with flags:
  accounting_period_ids  [array]
  accounts  [array]
  contract_ids  [array]
  customer_ids  [array]
  event_types  [array]
  filters  [array]
  journal_entry_ids  [array]
  pob_ids  [array]
  sort  [array]
  source_entity_ids  [array]

Use --edit to fill in a pre-built request body, or --data @file.json.


```
flexprice journal-entries list [flags]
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

* [flexprice journal-entries](flexprice_journal-entries.md)	 - Accounting entries posted by revenue recognition

