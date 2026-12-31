# Cloud providers

A cloud provider is an extension that speaks for one cloud vendor: it lists the servers of the accounts you set it up
with, says how each is, and starts, stops and restarts them. Persona puts every provider's servers in one list, links
them to your computers and holds the safety gates. The contract is
[Cloud host operations](../design/machine-cloud-ops.md); this page is about the extensions.

## One vendor, one extension

Each vendor is an extension of its own under `extensions/cloud-<vendor>`: its own process, its own secrets and its own
network list. A provider that breaks or is compromised reaches one vendor's account, and a vendor is added, updated or
removed without touching the others. Providers never call each other. They meet only in Persona, at the `cloud_hosts`
extension point.

Services that share one credential share an extension, so that a key is entered once:

| Extension | Providers | Vendor |
| --- | --- | --- |
| `cloud-aws` | `aws-ec2`, `aws-lightsail`, `aws-app-runner` | Amazon Web Services |
| `cloud-gcp` | `gcp`, `gcp-cloud-run` | Google Cloud |
| `cloud-solusvm` | `solusvm`, `solusvm2` | SolusVM panels |
| `cloud-oci`, `cloud-fly`, `cloud-render`, `cloud-lightning`, `cloud-hetzner`, `cloud-digitalocean`, `cloud-vultr`, `cloud-pterodactyl`, `cloud-virtualizor`, `cloud-proxmox` | one each | Oracle Cloud, Fly.io, Render, Lightning AI, Hetzner, DigitalOcean, Vultr, Pterodactyl, Virtualizor, Proxmox |
| `cloud-custom` | `custom` | Any server you describe yourself, with web hooks for its power |

Their READMEs list each one's settings, actions and states.

## The extension they replace

`cloud-hosts` held all of these vendors in one process. It is gone from the catalog, and nothing is carried over: a
secret belongs to the extension it was entered in, and one extension cannot read another's. To move on, install the
vendor's extension, enter the key again and link the computer again.

- A computer still linked through `cloud-hosts` shows that its vendor's extension is no longer installed, with
  **Connect again**. Persona asks nothing of the server and starts, stops or restarts nothing until the computer is
  linked again: on the **Cloud servers** page, **Link…** on its server offers that computer too, and replaces the old
  link.
- Uninstalling `cloud-hosts` deletes the keys you entered in it, whether or not you choose to keep its data, as for any
  extension. An installed copy does not uninstall itself: remove it in **Settings › Extensions**. Revoke the old key at
  the vendor as well if you make a new one.

## Regions

A region you did not name is not read. EC2, Lightsail and App Runner share the AWS credentials, but each has its own list
of regions: an empty Lightsail or App Runner list leaves that service out, even when EC2 uses the same region.

## Write one

```sh
python3 scripts/gen/new_extension.py cloud-example --name "Example Cloud" --template cloud-provider
```

This writes an extension that already runs and passes its tests against a made-up vendor. What is left is the vendor's
own part: its address, its server type, how its states map to Persona's and which actions a server offers in each state.
The generated README lists the four steps.

`pluginkit/cloud` holds what every vendor needs and must not get wrong:

- **Repeats.** The same `request_id` runs once. A repeat gets the first answer, also while the first is still running.
- **Secrets.** Errors and texts are cleaned of the keys the extension was given, and of anything that looks like one.
- **Limits.** Response sizes, redirects, timeouts and the number of instances.
- **Accounts.** A failing account is reported and the others are still listed.
- **Not set up.** A provider without its settings answers `not_signed_in` instead of failing to start.

`pluginkit/cloud/cloudtest` is the self-test. `Check` runs the protocol and manifest rules, `Reads` a vendor's list and
states, `Once` a repeated request, and `Refuses` an action the state does not allow. All of it runs offline against a fake
vendor.

## Rules a provider keeps

1. **Say only what the vendor said.** `running` means the vendor reports the server on. Whether the computer is connected
   to Persona is Persona's to say. A state you cannot read is `unknown`, never a guess.
2. **Never send a write twice.** When the answer to a start was lost, answer an error and let the next read say what
   happened.
3. **Offer only what works now.** `actions` is per server and per moment. Leave out what the state does not allow and what
   the vendor cannot do: Lightning AI, Vultr and Google Compute Engine have no graceful restart, so their providers offer
   none.
4. **Put money and limits in `state_detail`.** A balance, a price or a machine type that may change on start belongs there,
   in the vendor's own figures. A price the vendor does not report is said to be not reported.
5. **Name the vendor's hosts** under `permissions.network`, and ask in the README for a key limited to what the provider does.
