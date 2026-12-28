# Dari Link

Dari Link lets an app use the models and plans its users already have. This repository holds:

- **`dlink`**, the CLI that pairs a computer with Dari Link and serves the apps you approve.
- **Dari for Mac** (`macos/`) and **Dari for Windows** (`windows/`), which do the same from the menu bar and tray.
- **[`@mupt-ai/dari-link`](packages/link)**, the SDK for apps.

## Building An App

```bash
npm install @mupt-ai/dari-link
```

Follow the [Quickstart](https://docs.dari.dev/link/quickstart).

## Sharing This Computer

[Dari for Mac](https://dari.dev/download/mac) and [Dari for Windows](https://dari.dev/download/windows) include everything. From a terminal, install [`dari`](https://github.com/mupt-ai/dari) and `dlink`, then:

```bash
dlink pair CODE     # the code Dari Link shows
dlink status
dlink pause         # and resume
dlink unpair
```

Your plans' sign-ins stay with `dari` on this computer. `dlink` asks it to serve each approved request and never holds a plan's tokens.

## Developing

`packages/link` is developed in Dari's monorepo beside the gateway it builds on, and `dlink` and the apps are one Go module and one Swift package:

```bash
go vet ./... && go test ./... && go build ./...
(cd macos && swift test)
```
