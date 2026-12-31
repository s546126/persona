# Pterodactyl / Pelican

Lists the servers of a Pterodactyl or Pelican panel with your cloud servers: whether each is running, start, stop, restart, addresses and backups. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Panel address** | The address of the panel, such as https://panel.example.com. |
| **API key** | Secret. A client API key from the panel's Account > API Credentials. For several logins, one name=key per line. |

## Verify

```sh
go -C extensions/cloud-pterodactyl test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-pterodactyl
```

The tests run against fake vendor APIs only.
