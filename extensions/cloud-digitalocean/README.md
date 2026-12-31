# DigitalOcean

Lists your DigitalOcean Droplets with your cloud servers: whether each is running, start, stop, restart, addresses, snapshots and the console. The token is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **API token** | Secret. A personal access token with the droplet and snapshot scopes. For several accounts, one name=token per line. |

## Verify

```sh
go -C extensions/cloud-digitalocean test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-digitalocean
```

The tests run against fake vendor APIs only.
