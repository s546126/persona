# Render

Lists your Render services with your cloud servers: whether each is running, suspend, resume, restart, trigger a deploy and open the dashboard. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **API key** | Secret. A Render API key from Account Settings > API Keys. For several accounts, one name=key per line. |

## Verify

```sh
go -C extensions/cloud-render test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-render
```

The tests run against fake vendor APIs only.
