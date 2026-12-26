# AGENTS.md

Short rules for AI agents. People follow the same rules. If this page and the documents disagree, the
documents win; then correct this page.

## What this is

This Go module holds what several [MCP](https://modelcontextprotocol.io) servers share: starting a server
safely, marking text that somebody else wrote, errors that are safe to show, paging, and a Helm library
chart. It is not a server, it stores nothing, and it checks no token: a proxy in front of the server does that.

What is in it: the table in the [README](README.md). Do not copy versions into other pages.

## Who decides

The maintainer. Open an issue before you add a package or an option. The rule for adding is in
[docs/design.md](docs/design.md#the-rule-for-adding): two servers have it, or are about to.

## Neighbours

- [go-sdk](https://github.com/modelcontextprotocol/go-sdk) speaks the protocol. This module adds to it and
  does not replace it.
- [sluis](https://github.com/opwerm/sluis) gives the sign-in. Who may call a server is decided there.
- [atoom](https://github.com/opwerm/atoom) has general parts for server programs. Storage and models belong there.

## Check

```sh
devbox run -- just check
```

It needs no cluster and no account. CI runs the same recipe.

## How a change lands

- Branch from `main`, open a pull request. The job `check` must be green. Squash merge, no force push.
- A merge releases nothing. A release is a tag, because this is a Go module.
- A change of a chart template needs a look at `charts/testdata`: the test compares whole rendered charts.

## Only the maintainer

- Tags.
- Changes to `LICENSE` and to `.github/workflows`. Pull requests of strangers must run on GitHub's own runners.

## Never in this repository

- Host names, addresses, account names, names of private repositories, secrets. Use example names.
- Real mails, messages or files, also not in tests. Make them up.
- Anything that only one product needs.

## Before you act, read the page

| Before you | Read |
|---|---|
| add a package, an option or a dependency | [docs/design.md](docs/design.md) |
| return or log an error | README, "Rules that the code cannot enforce" |
| show text from outside to a model | README, the same section, and the package `tool` |
| change the chart library | the comments in `charts/mcp-lib/templates`, and `charts/chart_test.go` |
