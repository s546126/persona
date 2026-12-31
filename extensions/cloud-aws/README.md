# AWS

Lists your Amazon EC2 instances, Lightsail instances and App Runner services with your cloud servers: whether each is running, start, stop, restart, redeploy, addresses, snapshots and the console. The credentials are sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **EC2 regions** | The regions to look for EC2 instances in, such as us-east-1. Every profile of the AWS credentials secret is read in each of them. |
| **Lightsail regions** | The regions to look for Lightsail instances in. Leave empty when you do not use Lightsail. |
| **App Runner regions** | The regions to look for AWS App Runner services in. Leave empty when you do not use App Runner. |
| **AWS credentials** | Secret. The text of an AWS credentials file: a [default] profile (and more, each its own account) with aws_access_key_id and aws_secret_access_key. Use an IAM user limited to the EC2, Lightsail and App Runner actions this extension needs. |

## Services and regions

One credentials file serves EC2, Lightsail and App Runner. EC2 is read in **EC2 regions**; Lightsail and App Runner appear only once you name their regions, even when EC2 uses the same ones. Every profile of the file is an account of its own, named `<profile>/<region>`.

Requests are signed with AWS Signature Version 4 in plain Go; no AWS SDK is bundled.

## Verify

```sh
go -C extensions/cloud-aws test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-aws
```

The tests run against fake vendor APIs only.
