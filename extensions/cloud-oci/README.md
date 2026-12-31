# Oracle Cloud

Lists your Oracle Cloud compute instances with your cloud servers: whether each is running, start, stop, restart, addresses and the console, and checks whether an Always Free instance may be reclaimed for being idle. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Compartments** | The OCIDs of the compartments to list instances in. Leave empty to list the tenancy's root compartment. |
| **API configuration** | Secret. The text of an OCI configuration file: a [DEFAULT] profile with user, fingerprint, tenancy and region. |
| **API private key** | Secret. The PEM private key of the API signing key named by the fingerprint above (unencrypted). |

## Always Free instances

Oracle takes back Always Free instances it considers idle. **Keep-alive check** reads the instance's last seven days of metrics and says whether it is at risk. It changes nothing.

## Verify

```sh
go -C extensions/cloud-oci test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-oci
```

The tests run against fake vendor APIs only.
