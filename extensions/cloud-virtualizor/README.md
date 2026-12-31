# Virtualizor

Lists the servers of a Virtualizor panel with your cloud servers: whether each is running, start, stop, restart and addresses. The credentials are sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Panel address** | The address of the Virtualizor end-user panel, with its port, such as https://vps.example.com:4083. |
| **Certificate fingerprint** | Only for a panel with a self-signed certificate: the SHA-256 fingerprint of that certificate. |
| **API key and password** | Secret. From the end-user panel's API Credentials, as key:password. For several accounts, one name=key:password per line. |

## Verify

```sh
go -C extensions/cloud-virtualizor test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-virtualizor
```

The tests run against fake vendor APIs only.
