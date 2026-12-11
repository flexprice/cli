## flexprice checkout

Hosted checkout sessions

### Options

```
  -h, --help   help for checkout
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

* [flexprice](flexprice.md)	 - Flexprice CLI — usage-based billing from your terminal
* [flexprice checkout cancel](flexprice_checkout_cancel.md)	 - Cancel checkout session
* [flexprice checkout create](flexprice_checkout_create.md)	 - Create checkout session
* [flexprice checkout delete](flexprice_checkout_delete.md)	 - Delete checkout session
* [flexprice checkout list](flexprice_checkout_list.md)	 - Query checkout sessions
* [flexprice checkout retrieve](flexprice_checkout_retrieve.md)	 - Get checkout session

