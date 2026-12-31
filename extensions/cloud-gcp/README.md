# Google Cloud

Lists your Compute Engine machines and Cloud Run services and jobs with your cloud servers: whether each is running, start, stop, run a job, scale to zero, addresses, snapshots and the console. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **More projects** | More project ids to read with the first service account key of the secret. Leave empty to read only each key's own project. |
| **Cloud Run regions** | The regions to look for Cloud Run services and jobs in, such as us-central1 (use "-" for all regions). Leave empty when you do not use Cloud Run. |
| **Service account key** | Secret. The JSON key file of a service account with the Compute Instance Admin and/or Cloud Run Admin roles. Paste several keys one after another for several projects. |

## Projects and regions

Each service account key reads its own project; **More projects** are read with the first key. Cloud Run appears only once you name its regions (`-` for all of them).

Compute Engine has no graceful restart in its API, so a machine offers a shutdown and a force restart.

## Verify

```sh
go -C extensions/cloud-gcp test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-gcp
```

The tests run against fake vendor APIs only.
