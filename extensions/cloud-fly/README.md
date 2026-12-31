# Fly.io

Lists your Fly.io Machines with your cloud servers: whether each is running, start, stop, restart, suspend and addresses. The token is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Apps** | Optional list of Fly.io app names whose machines to list. Leave empty to discover apps from your Fly.io organizations. |
| **Organizations** | Optional list of Fly.io organization slugs to discover apps in when no app names are set (defaults to personal). |
| **API token** | Secret. A Fly.io personal, org or deploy API token for the Machines API. For several accounts, one name=token per line. |

## Verify

```sh
go -C extensions/cloud-fly test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-fly
```

The tests run against fake vendor APIs only.
