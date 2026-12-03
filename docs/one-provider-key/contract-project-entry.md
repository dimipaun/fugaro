# The project's provider entry (PK1)

Task **PK1** of [implementation-plan.md](implementation-plan.md). What it states is **D3670** (a
repository with no entry of its own is served the project's, bounded by the published policy and
`allow_data_to`), **D3671** (the entry's name is `provider-key--<provider>`), **D3672** (a
repository's own entry is kept where its value differs and the reader prefers it; the project's
serves otherwise), **D3673** (the Anthropic `--project` entries collapse the same way) and **D3674**
(D3008 is amended: one key per provider, a per-repository entry only as D3672's override), with
**F2** (the entry was also the access binding, and something else must say which repositories may
spend the key), **F14** (what D3670 changes, and that `allow_data_to` is the binding after it) and
**F33** (why the family is new) behind the rules. The Go is
`internal/credsvc/provider_project_wire.go`; the loader is `internal/credsvc/bundle.go`; the
resolver's callers are `internal/credsvc/cascade.go` and `internal/credsvc/provider_wire_bundle.go`;
the schema is `schemas/creds-bundle.schema.json`.

**PK2** (the writers), **PK3** (`update`'s convergence), **PK4** (the sibling documents), **PK5**
(the route's gate) and **PK6** (the CLI's readers) are written against this document. A side that
finds it wrong or incomplete raises a change request
([docs/contract-first-decoupling](../contract-first-decoupling/spec.md)) rather than working around
it.

## The name

`ProjectProviderKey(provider)` builds `provider-key--<provider>`; `ProjectProviderByKey(key)` reads
the provider back or refuses. The provider is the whole remainder after the prefix, held to
`ValidProviderName` — a provider name may itself hold a doubled dash, so there is no separator to
split on and none is placed. The family is **injective**: one name per provider, so one document
holds one entry per provider and no key means two credentials.

The one provider name the rule refuses is `project`: its key would be `provider-key--project`, which
is `config.ProviderKeyAccount`, the existing single project key's own spelling. Refusing it keeps
the two entries apart instead of making one name mean two credentials (D3671).

The name is outside every family the document already has, and the guard is structural rather than a
list: the doubled dash is the family's marker, and `config.ClaudeAccountNameRE` refuses a doubled
dash, so no name here can be an account's. It is likewise never a `KeyCredentialSecret` name or any
credential's derived secret name, so a provider legally named after another credential
(`anthropic-api-key`, `provider-key`) still reads as this family and never as that credential.

## The loader and the schema

The family is `KindProviderProject`, at tier C. Its value is the provider key's own shape: `key`,
`base_url` and `auth` (`bearer` or `x-api-key`), held to the same rules — `providerValue`, the base
URL through `config.CheckProviderBaseURL` — and with no copy marker (the project's entry is written
for the project and copied out of no repository's container). A duplicate provider, an unknown
field, a bad value or a name outside the rule refuses the document whole.

`schemas/creds-bundle.schema.json` reads the same shape under a `patternProperties` branch and the
same key rule under a `propertyNames` branch; `provider-key--project` is in the schema's
`propertyNames.not`, so the loader and the schema accept and refuse the same documents
(`TestBundleSchemaMatchesTheLoader`).

## The resolver

`ResolveProviderKey(b, slug, provider)` answers `(ProviderKeyEntry, documentKey, ok)`:

- the repository's own entry, read by C1's accessor (`ReadProviderKey`) — the override (D3672);
- else the project's entry for that provider;
- else none, which is what `provider_not_served` means: **neither** a repository entry nor a project
  entry exists (F14(5)).

The resolver never reads a provider's entry through the account axis and never serves the single
`provider-key--project` entry to a routed provider call.

## What the writers may rely on

- A project-wide writer writes `provider-key--<provider>` once, for the project (PK2).
- A repository-scope writer keeps writing the repository entry (`repo-credential--<slug>--<provider>`):
  it is D3672's override, and the resolver prefers it.
- The name rule refuses a provider named `project`, so no writer can make the new family's key the
  existing project key's.

## What the readers may rely on

- The cascade's offering reads through the resolver: `ownNamedEntries` and `ownNamedEntry` offer the
  repository's entry where it holds one and the project's where it does not, at tier C.
- A reader that must see the project entry (the provider route, `doctor`, the workspace share, the
  credentials listing) reads through `ResolveProviderKey`; after the collapse `ProviderKeysServed`
  stays on for every repository the project entry serves (PK6).
- The bound reaches the offering and not only the route: `ownNamedEntries`' project arm serves the
  entry to every repository whose published policy names the provider, so before any writer writes
  the family (PK2) PK5's `allow_data_to` gate must bind that path as well as the provider route
  (D3670, F14) — PK5's file list gains `internal/credsvc/cascade.go`. Until it does, the bound D3670
  names is a rule of the route alone.

## What `update` may rely on

- The repository's entry is the override; `update` deletes only entries it **proved equal** to the
  project's, compared in memory, and keeps a differing one with one line naming the repository and
  why (D3672, PK3).
- It never deletes the last entry that serves a repository, judged by the route's own predicate, and
  it reads the project entry back first (T1, M3).
- A writer that would write the project entry on a service below PK1's release is refused
  (`projectProviderEntrySince`): an old service refuses a document holding the new family whole.

## No value anywhere

No credential's value reaches output, a log line, an audit line or an error — including the
in-memory equality comparison `update` makes (F9). A refusal names the field, never its content, and
a test fixture carries no secret-shaped literal.
