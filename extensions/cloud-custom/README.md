# Custom hosts

Lists servers without an API with your cloud servers: you say the address, how to check it, when it expires and how it renews; start, stop and renew go through your own webhooks. The token is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Hosts** | One server without an API per line, as key=value pairs separated by semicolons: name=free-vps; address=203.0.113.10; probe=tcp:22; start=/free-vps/start; stop=/free-vps/stop; console=https://panel.example.com/vps/1; expires=2027-01-31; term_days=30. See the extension's guide for every key. |
| **Webhook address** | The address your own webhooks live at, such as https://hooks.example.com. A custom host's start, stop and renew paths are added to it. |
| **Webhook token** | Secret. Optional. At least 8 characters, sent as a Bearer token with every webhook call of the custom hosts. |

## Writing a host

One host per line, as `key=value` pairs separated by semicolons:

```text
name=free-vps; address=203.0.113.10; probe=tcp:22; start=/free-vps/start; stop=/free-vps/stop; console=https://panel.example.com/vps/1; expires=2027-01-31; term_days=30
```

| Key | Meaning |
| --- | --- |
| `name` | Required. The host's id: lowercase letters, digits, `.`, `_` and `-` |
| `title`, `address`, `private_address` | What it is called, its public address or host name, and its private address |
| `probe` | `tcp:22`, `http:80/health` or `https:443/health` on the address, or a whole https address |
| `start`, `stop`, `reboot`, `hard_reset`, `force_stop`, `renew` | A webhook: a path added to **Webhook address**, or a whole https address |
| `method` | `POST` (default) or `GET`, for every webhook of the host |
| `console` | The https address of its page at the provider |
| `expires`, `renews`, `term_days`, `auto_renew`, `keepalive_days`, `spot` | When it ends, renews and may be taken back |
| `region`, `zone`, `size`, `arch`, `os`, `cpu`, `memory_mb`, `disk_gb` | Shown as you wrote them |

An action without a webhook is not offered. **Renew** moves the dates by `term_days` (30 when not set) and calls the renewal webhook when there is one. **Check reachability** runs the probe and changes nothing.

## Verify

```sh
go -C extensions/cloud-custom test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-custom
```

The tests run against fake vendor APIs only.
