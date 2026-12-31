# Vultr

Lists your Vultr servers with your cloud servers: whether each is running, start, force restart, power off, addresses, snapshots and the console. Vultr has no graceful shutdown or restart. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **API key** | Secret. The API key from the Vultr account settings. For several accounts, one name=key per line. |

## No graceful shutdown

Vultr's API can only cut the power and reset a running server, so the extension offers **Power off** and **Force restart**, which can lose data, and never **Shut down** or **Restart**.

## Verify

```sh
go -C extensions/cloud-vultr test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-vultr
```

The tests run against fake vendor APIs only.
