# buf-plugin-boundaries

A [Buf](https://buf.build) lint plugin that enforces architectural import boundaries between Protobuf packages.

## The Problem

Protobuf repositories grow fast, and import graphs drift quietly. A public API starts pulling types from an internal billing package. A mobile client schema imports a desktop-only message. Shared foundation packages pick up upward dependencies on feature domains.

Built-in `buf lint` rules check naming, structure, and wire safety. They do not know which packages belong to which architectural layer. `buf-plugin-boundaries` adds a `PACKAGE_BOUNDARY` rule that maps packages to named scopes and blocks disallowed imports right on the offending `import` line.

## Installation

### Pre-built Binaries

Download an archive for Linux, macOS, or Windows (`amd64` / `arm64`) from [GitHub Releases](https://github.com/sudorandom/buf-plugin-boundaries/releases) and place `buf-plugin-boundaries` on your `PATH`.

### Using mise

```sh
mise use -g github:sudorandom/buf-plugin-boundaries
```

### Using Go

```sh
go install github.com/sudorandom/buf-plugin-boundaries/cmd/buf-plugin-boundaries@latest
```

## Quick Start

Add `PACKAGE_BOUNDARY` to `lint.use` and configure `buf-plugin-boundaries` under `plugins` in `buf.yaml`.

The `buf.plugin.option.v1` protocol supports flat primitive values and homogeneous lists, not nested YAML maps. This plugin takes its ordered scope list as a YAML block string under `options.config`. That keeps all configuration inline in `buf.yaml`, avoids filesystem reads, and works the same for local binaries and remote Wasm plugins.

```yaml
version: v2
modules:
  - path: proto
lint:
  use:
    - STANDARD
    - PACKAGE_BOUNDARY
plugins:
  - plugin: buf-plugin-boundaries
    options:
      config: |
        scopes:
          - name: common
            match: ["acme.common.**", "acme.types.**"]
          - name: private
            match: ["**.*internal*.**", "acme.private.**"]
            can_import: ["public", "common"]
          - name: mobile
            match: ["acme.mobile.**"]
            can_import: ["public", "common"]
          - name: desktop
            match: ["acme.desktop.**"]
            can_import: ["public", "common"]
          - name: public
            match: ["acme.public.**", "acme.*.v*"]
            can_import: ["common"]
          # Plain catch-all scope evaluated last
          - name: other
            match: ["**"]
            can_import: ["public", "common"]
```

Run `buf lint`:

```text
proto/acme/billing/v1/invoice.proto:5:1:Package "acme.billing.v1" (scope "public") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: common. (PACKAGE_BOUNDARY)
proto/acme/common/v1/bad_common.proto:5:1:Package "acme.common.v1" (scope "common") cannot import "acme/public/v1/catalog.proto" (package "acme.public.v1", scope "public"); allowed scopes: none (same scope only). (PACKAGE_BOUNDARY)
proto/acme/mobile/v1/home.proto:5:1:Package "acme.mobile.v1" (scope "mobile") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: public, common. (PACKAGE_BOUNDARY)
proto/acme/mobile/v1/home.proto:6:1:Package "acme.mobile.v1" (scope "mobile") cannot import "acme/desktop/v1/workspace.proto" (package "acme.desktop.v1", scope "desktop"); allowed scopes: public, common. (PACKAGE_BOUNDARY)
```

## How Scope Resolution Works

Scopes are evaluated top to bottom. The first matching scope wins.

- A scope matches a package name when at least one `match` pattern succeeds and no `exclude` pattern succeeds.
- `*` matches characters within a single dot-separated segment via Go's `path.Match`.
- `**` matches zero or more whole segments. For example, `acme.common.**` matches `acme.common`, `acme.common.v1`, and `acme.common.money.v1`, but not `acme.commoner.v1`.
- Imports within the same scope are always allowed.
- `can_import` lists other scope names that packages in this scope may import. Omitting `can_import` restricts packages in that scope to same-scope imports only.
- Unknown scope names in `can_import`, duplicate scope names, invalid globs, and unrecognized YAML keys fail fast with a configuration error.

## Plugin Options

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `config` | `string` | required | YAML block defining the ordered `scopes` list |
| `require_scope` | `bool` | omitted (`false`) | Set to `true` to report an error on local files whose package matches no scope |
| `check_wkt` | `bool` | omitted (`false`) | Set to `true` to apply scope checks to `google.protobuf` well-known types |

> [!NOTE]
> `buf.plugin.option.v1` requires boolean plugin options to be `true` whenever present. Omit `require_scope` or `check_wkt` to leave them disabled.

## More Examples

### Strict Layered Backend with `require_scope` and `exclude`

Enable `require_scope: true` to catch new packages that forgot to declare a boundary. Combine it with `exclude` to carve out experimental or deprecated subpackages.

```yaml
version: v2
modules:
  - path: proto
lint:
  use:
    - STANDARD
    - PACKAGE_BOUNDARY
plugins:
  - plugin: buf-plugin-boundaries
    options:
      require_scope: true
      config: |
        scopes:
          - name: shared
            match: ["shop.shared.**"]
          - name: domain
            match: ["shop.orders.**", "shop.inventory.**"]
            exclude: ["**.experimental.**"]
            can_import: ["shared"]
          - name: gateway
            match: ["shop.gateway.**"]
            can_import: ["domain", "shared"]
```

### External BSR Dependencies

An imported package that matches no scope is ignored. That makes two patterns work cleanly for third-party modules such as `buf.validate` or `google.api`:

1. Scope only your own namespace (`acme.**`) and omit a `**` catch-all. External dependencies remain unscoped and importable anywhere.
2. Keep a `**` catch-all at the bottom and place an explicit `external` scope above it, then list `"external"` in `can_import` for scopes permitted to use third-party schemas:

```yaml
scopes:
  - name: external
    match: ["buf.validate.**", "google.api.**", "google.rpc.**"]
  - name: common
    match: ["acme.common.**"]
    can_import: ["external"]
  - name: public
    match: ["acme.public.**"]
    can_import: ["common", "external"]
  - name: other
    match: ["**"]
    can_import: ["public", "common"]
```

### Enforcing Rules on Well-Known Types

`google.protobuf` imports (such as `google/protobuf/timestamp.proto`) are skipped by default so a `match: ["**"]` catch-all does not break standard Protobuf imports. Set `check_wkt: true` to include well-known types in boundary evaluation:

```yaml
plugins:
  - plugin: buf-plugin-boundaries
    options:
      check_wkt: true
      config: |
        scopes:
          - name: wkt
            match: ["google.protobuf"]
          - name: common
            match: ["acme.common.**"]
            can_import: ["wkt"]
```

## Development

This repository uses [mise](https://mise.jdx.dev) to manage Go, Buf, `golangci-lint`, GoReleaser, and `just`.

```sh
mise install
just test
just lint
just build
```

Verify the GoReleaser configuration locally:

```sh
just release-snapshot
```

## License

Apache 2.0. See [LICENSE](LICENSE).
