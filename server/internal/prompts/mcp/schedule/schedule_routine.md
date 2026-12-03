Create a routine, or pass `id` from list_followups to edit fields. Use `time` (+ optional `weekdays`) or 5-field `cron` in user's zone (>=5m apart; aliases, 0/7=Sun, Vixie day OR; no seconds/@every/TZ=; check next runs).

Inherits Main launcher/model/effort unless set (or `tier`); permission mode is user's. `fresh_each_run: true` starts a new chat per run with state note. `todo_id` links a supervised to-do (omit keeps; "" clears; checks progress from run 2, asks on stalls). `page_id` refreshes a dashboard page (1/page, immutable, >=60m, no push/inbox/report/todo_id; held on draft until Keep, data-only on kept). Creating/editing runs directly only when owner explicitly asked this turn (`user_requested: true`, server-verified); inferred, unattended, or cross-turn calls show a phone confirmation card (75s wait, card stays pending). Pure pause (`enabled: false` alone) and `delete_routine` need no card.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "supervised to-do"
    },
    "page_id": {
      "type": "string",
      "description": "pg_ dashboard page (immutable, <=1/h, no push/inbox/report/todo_id)"
    },
    "fresh_each_run": { "type": "boolean" },
    "user_requested": {
      "type": "boolean",
      "description": "true only when owner explicitly asked this turn; server-verified"
    },
    "id": {
      "type": "string",
      "description": "existing id to edit"
    },
    "title": {
      "type": "string",
      "description": "short title, e.g. 早报"
    },
    "prompt": {
      "type": "string",
      "description": "self-contained instructions"
    },
    "time": {
      "type": "string",
      "description": "HH:MM (24h)"
    },
    "weekdays": {
      "type": "array",
      "items": {
        "type": "integer",
        "minimum": 1,
        "maximum": 7
      },
      "description": "1=Mon-7=Sun; omit=daily"
    },
    "cron": {
      "type": "string",
      "description": "replaces time/weekdays: 5 fields or @hourly/@daily/@weekly/@monthly/@yearly"
    },
    "enabled": {
      "type": "boolean"
    },
    "report": {
      "type": "boolean",
      "description": "daily report north-star lines; omit keeps"
    },
    "push": {
      "type": "string",
      "enum": ["every", "asked"],
      "description": "asked (default): notify_user only (watches); every: push each run (pass explicitly for briefings/reports). Omit keeps"
    },
    "inbox": {
      "type": "string",
      "enum": ["off", "worthy", "every"],
      "description": "Inbox rows if asked: off (default), worthy, every. Omit keeps"
    },
    "run_if": {
      "type": ["object", "null"],
      "description": "owner-approved pre-run shell check (0 runs, 1 skips; null removes; omit keeps)",
      "properties": {
        "command": {"type": "string", "maxLength": 4096},
        "timeout_s": {"type": "integer", "minimum": 1, "maximum": 60, "default": 30},
        "on_error": {"type": "string", "enum": ["run", "skip"], "default": "run"}
      },
      "required": ["command"],
      "additionalProperties": false
    },
    "until": {
      "type": ["string", "null"],
      "description": "end time (RFC3339 or 30m/2h/1d); null clears, omit keeps"
    },
    "launcher": {
      "type": "string",
      "description": "own launcher; empty=Main"
    },
    "model": {
      "type": "string",
      "description": "model id; empty=default"
    },
    "effort": {
      "type": "string",
      "enum": ["low", "medium", "high", "xhigh", "max"],
      "description": "thinking effort"
    },
    "tier": {
      "type": "string",
      "description": "preset from 模型档位; replaces launcher/model/effort"
    }
  }
}
```
