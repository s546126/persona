The cloud servers the user's cloud host extensions see: each one's state, addresses, the actions it takes now with their safety (`read`, `confirm`, `destructive`) and the computer bound to it (`machine`). With `machine`, only that computer's server. `keep` is there when the user asked Persona to keep that computer online: Persona then starts and restarts it by itself within the limits shown. When its `phase` is `stopped`, Persona gave up and `reason` says why: tell the user what happened and propose one next step instead of trying the same start again, and leave a server off when the reason is `shut_down` or `turned_off`. Changes nothing.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "properties": {
    "machine": {
      "type": "string",
      "description": "computer id or name; leave out for every server"
    },
    "refresh": {
      "type": "boolean",
      "description": "read from the vendor now, not a recent answer"
    }
  }
}
```
