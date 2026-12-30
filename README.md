# ortoo

ortoo is a small read-only MCP server that answers how Crossplane managed
resources get their identity: external names, cloud IDs, pinnability, and
wedge risk. It works entirely from a bundled dataset and never talks to a
cloud or a cluster.

The name: ortoo were the Mongol relay stations that passed messages across
the steppe.

![Terminal demo: an MCP client lists the ortoo tools over stdio, then asks how a function app gets its identity, how to import a storage account, and which Azure web kinds can wedge.](docs/img/ortoo.gif)

## Tools

- `explain_kind`: how does a kind get its identity, and is it safe to pin?
  Example: query `LinuxWebApp` returns the identity class, the cloud ID
  template `Microsoft.Web/sites/{name}`, wedge risk, known issues, and one
  advice line.
- `terraform_to_crossplane`: which Crossplane kind does a Terraform type map
  to? Example: `azurerm_storage_account` returns `storage.azure.upbound.io`
  plus an Observe-only import manifest with the fields that identify the
  resource, and where the external-name is in a Terraform state.
- `cloud_id_to_kind`: which kind owns this cloud ID? Example:
  `/subscriptions/.../providers/Microsoft.Storage/storageAccounts/acc1`
  matches `azurerm_storage_account`.
- `list_wedge_risk`: which kinds have high wedge risk, meaning the cloud
  assigns the ID and the provider may lose it? Example: provider `azure`
  lists every provider-generated kind, capped at 200.

## Resources

- `ortoo://dataset`: the provider versions and record counts in this build.
- `ortoo://kind/{terraform_type}`: the identity rules of one resource type, for
  example `ortoo://kind/azurerm_storage_account`.

## Prompts

- `import_resource`: write an Observe-only manifest for a cloud resource that
  already exists, from its cloud ID.
- `review_composition`: check a Composition for external-name mistakes.

## Install

```sh
go install github.com/efekaya-devops/crossplane-identity-mcp@latest
```

Or download a binary from the
[releases](https://github.com/efekaya-devops/crossplane-identity-mcp/releases).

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
`data/SOURCE` names the dataset release that is embedded, and
`explain_kind` shows the provider version of each record. A weekly check opens a
pull request when the dataset has a new release.

## Limits

The rules are read from provider source code, not from running providers, so
some rows are incomplete or wrong. `custom` records are not analysed per
record, Azure cloud resource types are empty for some kinds, and known
upstream template typos are kept as written. The dataset README lists the
open points. Answers are advice for a human to check, not a guarantee.

Read-only, offline, no cloud or cluster access.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).