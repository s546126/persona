# Hetzner Cloud

Lists your Hetzner Cloud servers with your cloud servers: whether each is running, start, stop, restart, addresses, snapshots and the console. The token is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **API token** | Secret. A read and write API token of a Hetzner Cloud project. For several projects, one name=token per line. |

## Verify

```sh
go -C extensions/cloud-hetzner test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-hetzner
```

The tests run against fake vendor APIs only.
