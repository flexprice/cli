## flexprice tasks

Background jobs and their status

### Options

```
  -h, --help   help for tasks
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
* [flexprice tasks create](flexprice_tasks_create.md)	 - Import a CSV of usage events
* [flexprice tasks download](flexprice_tasks_download.md)	 - Download task export file
* [flexprice tasks list](flexprice_tasks_list.md)	 - List tasks
* [flexprice tasks result](flexprice_tasks_result.md)	 - Get task processing result
* [flexprice tasks retrieve](flexprice_tasks_retrieve.md)	 - Get a task
* [flexprice tasks update-status](flexprice_tasks_update-status.md)	 - Update task status

