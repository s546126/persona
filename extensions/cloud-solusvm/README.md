# SolusVM

Lists the servers of a SolusVM 1 or SolusVM 2 panel with your cloud servers: whether each is running, start, stop, restart and addresses. Set up either version, or both. The credentials are sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **SolusVM 1 panel address** | The address of a SolusVM 1 panel (its client API), such as https://vps.example.com:5656. |
| **SolusVM 1 certificate fingerprint** | Only for a panel with a self-signed certificate: the SHA-256 fingerprint of that certificate. The connection is then accepted for this certificate only. |
| **SolusVM 2 panel address** | The address of a SolusVM 2 panel, such as https://vps.example.com. |
| **SolusVM 1 API key and hash** | Secret. From the panel's API page, as key:hash. SolusVM 1 has one pair per server: for several servers, one label=key:hash per line. |
| **SolusVM 2 API token** | Secret. An API token from the SolusVM 2 user area. For several accounts, one name=token per line. |

## Two versions

SolusVM 1 and SolusVM 2 are separate providers with their own address and credential. Set up the one your host runs; the other stays out of the way.

## Verify

```sh
go -C extensions/cloud-solusvm test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-solusvm
```

The tests run against fake vendor APIs only.
