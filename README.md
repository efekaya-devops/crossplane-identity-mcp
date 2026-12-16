# ortoo

ortoo is a small read-only MCP server that answers how Crossplane managed
resources get their identity: external names, cloud IDs, pinnability, and
wedge risk. It works entirely from a bundled dataset and never talks to a
cloud or a cluster.

The name: ortoo were the Mongol relay stations that passed messages across
the steppe.

## Tools

- `explain_kind`: how does a kind get its identity, and is it safe to pin?
  Example: query `LinuxWebApp` returns the identity class, the cloud ID
  template `Microsoft.Web/sites/{name}`, wedge risk, known issues, and one
  advice line.
- `terraform_to_crossplane`: which Crossplane kind does a Terraform type map
  to? Example: `azurerm_storage_account` returns `storage.azure.upbound.io`
  plus a minimal Observe-only import manifest.
- `cloud_id_to_kind`: which kind owns this cloud ID? Example:
  `/subscriptions/.../providers/Microsoft.Storage/storageAccounts/acc1`
  matches `azurerm_storage_account`.
- `list_wedge_risk`: which kinds have high wedge risk, meaning the cloud
  assigns the ID and the provider may lose it? Example: provider `azure`
  lists every provider-generated kind, capped at 200.

## Install

```sh
go install github.com/efekaya-devops/crossplane-identity-mcp@latest
```

Add it to Claude Code:

```sh
claude mcp add ortoo -- crossplane-identity-mcp
```

Or use it in any MCP client:

```json
{
  "mcpServers": {
    "ortoo": {
      "command": "crossplane-identity-mcp"
    }
  }
}
```

## Data

The identity rules are generated from the crossplane-contrib
provider-upjet-* providers (Apache-2.0) via
[crossplane-external-names](https://github.com/efekaya-devops/crossplane-external-names).
The embedded copy is the dataset at commit 1b65b61, built from
provider-upjet-azure v3.0.0, provider-upjet-aws v2.10.0 and
provider-upjet-gcp v3.2.0 (also recorded in `data/SOURCE`).

## Limits

The rules are read from provider source code, not from running providers, so
some rows are incomplete or wrong. `custom` records are not analysed per
record, Azure cloud resource types are empty for some kinds, and known
upstream template typos are kept as written. The dataset README lists the
open points. Answers are advice for a human to check, not a guarantee.

Read-only, offline, no cloud or cluster access.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).