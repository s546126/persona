# Lightning AI

Lists your Lightning AI Studios with your cloud servers: whether each runs or sleeps, why it stopped, the credits and storage Lightning reports, and start and stop. The key is sealed on the Hub for this extension only.

[How cloud providers work](../../docs/extensions/cloud-providers.md) · [Manifest](persona-extension.json)

## Settings

| Setting | What it is |
| --- | --- |
| **Service-account key** | Secret. A service-account key (lit_sa_…) that an administrator of a Lightning AI organization creates under Service accounts, with the Member role in the teamspaces to manage. A free plan probably cannot use one: Lightning asks for a Pro, Teams or Enterprise organization where its own tools take such a key (https://lightning.ai/docs/platform/developers/reference/cli/code). Keys expire after 30 days to 1 year. For several accounts, one name=key per line. |

## Setting it up

1. In the Lightning AI organization's settings, an administrator creates a **service account**, gives it the **Member** role in the teamspaces to manage and copies its key, which starts with `lit_sa_` ([Manage service accounts](https://lightning.ai/docs/platform/team-management/organizations/manage-service-accounts)).
2. Paste the key into this extension's **Service-account key** setting. It is a sealed secret; the access token it is exchanged for stays in memory.

- **Not confirmed: free and personal accounts.** Service accounts belong to an organization. [Creating an organization is free](https://lightning.ai/docs/platform/overview/setups/startups), but the free plan is probably not enough. Lightning does not say so for service accounts in general, yet its [`lightning code` page](https://lightning.ai/docs/platform/developers/reference/cli/code) asks for a service-account key from an organization with a Pro, Teams or Enterprise plan. Look for **Service accounts** in your organization's settings before relying on this; without a key this provider cannot be used. Older personal API keys are not accepted here.
- A key lasts 30 days to 1 year, 90 days by default. When it expires, the provider says that Lightning refused the key.
- **Member** is enough: it [can start Studios and jobs](https://lightning.ai/docs/platform/team-management/organizations/manage-service-accounts). A role that is too small shows as Lightning's own refusal.

## After a restart

Files in the home folder, the conda environment and packages installed with apt are kept. [Running programs are not](https://lightning.ai/docs/platform/build/ai-studio), so **Persona Link does not come back by itself**: start it from `~/.lightning_studio/on_start.sh`, which [runs each time the Studio starts](https://lightning.ai/docs/overview/ai-studio/on-start-actions). Without that, starting may use credits while the computer stays offline in Persona; the provider says so before you start it.

## Machine, price and credits

- Persona asks for no machine, so Lightning decides. Its SDK says that is the machine saved on the Studio, which can be a paid GPU; its [auto-sleep page](https://lightning.ai/docs/platform/build/ai-studio/auto-sleep) says a Studio that slept comes back on the teamspace's default machine. The provider names the saved one and says that it may differ.
- A stopped Studio has no price in Lightning's answer, so it reads "price not reported"; see [Pricing](https://lightning.ai/pricing). Lightning bills in credits, and [1 credit is 1 US dollar](https://lightning.ai/docs/platform/overview/faq/billing). The API does not say whether its `balance` and `price` numbers are credits, so they are shown as reported, without a unit.
- Lightning can accept a start and only then find no free machine or no credits. The provider watches for that for a few seconds and answers with Lightning's reason; a later one shows in the Studio's notes.
- The provider's own words come in English and Chinese, as for every provider of this extension; Lightning's are passed on as written.

## Lightning's own rules

Read on 2026-12-25; Lightning can change them.

| Rule | Source |
| --- | --- |
| The free plan runs one CPU Studio for free, and it has to be restarted every 4 hours | [Pricing](https://lightning.ai/pricing) |
| An idle Studio sleeps after 10 minutes by default; the free plan can choose 2 or 10 minutes | [Auto-sleep](https://lightning.ai/docs/platform/build/ai-studio/auto-sleep) |
| A program that only waits for requests does not count as activity, so Persona Link alone may not keep a Studio awake | [AI Studio](https://lightning.ai/docs/platform/build/ai-studio) |
| A sleeping Studio costs no compute; its storage is still billed | [Auto-sleep](https://lightning.ai/docs/platform/build/ai-studio/auto-sleep) |
| The first 10 GB of storage are free | [Billing](https://lightning.ai/docs/platform/overview/faq/billing) |
| When the credits run out, Lightning warns and then shuts down all workloads and Studios | [Billing](https://lightning.ai/docs/platform/overview/faq/billing) |

Unclear in Lightning's pages: the free plan's storage limit ([Pricing](https://lightning.ai/pricing) says 50 GB, [Billing](https://lightning.ai/docs/platform/overview/faq/billing) 200 GB), the size of its credit grant, and whether the 4-hour limit stops a Studio or starts charging for it.

## Verify

```sh
go -C extensions/cloud-lightning test -race -count=1 ./...
bash scripts/extensions/package.sh cloud-lightning
```

The tests run against fake vendor APIs only.
