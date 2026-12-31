# Proxmox VE

Lists the virtual machines and containers of your Proxmox VE with your cloud servers: whether each is running, start, stop, restart, addresses, snapshots and the console. The token is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Address** | The address of a Proxmox VE node or cluster, with its port, such as https://pve.example.com:8006. |
| **Certificate fingerprint** | Only for a node with a self-signed certificate: the SHA-256 fingerprint of that certificate (pvenode cert info shows it). |
| **API token** | Secret. An API token as Proxmox shows it once: user@realm!tokenid=secret. Give it only the VM.Audit, VM.PowerMgmt and VM.Snapshot privileges, and VM.GuestAgent.Audit (VM.Monitor before Proxmox VE 9) so the addresses of virtual machines can be read. For several tokens, one name=user@realm!tokenid=secret per line. |

## Verify

```sh
go -C extensions/cloud-proxmox test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-proxmox
```

The tests run against fake vendor APIs only.
