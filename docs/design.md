# What belongs here

This module is what a second server would otherwise copy, where a mistake in
the copy is a security hole or an outage. Today that is:

- **The HTTP side.** The server checks no token, so it must listen on loopback,
  serve MCP and nothing else on that listener, hold no session (a rollout would
  strand clients) and stop within its grace time.
- **What reaches a model.** Third-party text is cleaned of what hides or
  reorders text, and longer texts are fenced with a nonce per result.
- **What leaves in errors and logs.** The client gets a fixed sentence. The log
  gets what the error's type says, never its text.
- **Paging.** A cursor is a key in the results of one query, not an offset.
- **The pod.** One proxy per resource, the Service and the NetworkPolicy open
  to the proxies only, the route and its metadata paths.

## What does not belong

- Anything about one product: tools, schemas, API shapes, protocols (IMAP,
  MTProto).
- Storage. No database driver: a server that needs one brings it. (`Reason`
  knows PostgreSQL's errors only through the `SQLState` method.)
- Authentication and authorisation. The proxy and the issuer's policy do that.
- Flags and configuration. Each server keeps its own.
- Things only one server has: leader election, sidecars, volumes, session
  affinity, elicitation (and so a server with sessions).

## The rule for adding

Two servers have it, or are about to, and it is more than a few lines. An
option nobody passes is not added.

## Decisions

- `Reason` allows rather than scrubs. A scrubber would have to recognise every
  host, path and user name in a sentence written by someone else (an IMAP
  server, for one); the list of known error types cannot miss that way. The
  price: an unknown error is logged as its Go type.
- The chart library renders one form of the proxy, the strictest one the three
  charts had. Differences between them that were accidental are gone.
- The library's templates take a dict and return one object or container. A
  chart keeps its own Deployment: that is where the servers differ.
- This module stays on its own and does not become a part of
  [atoom](https://github.com/opwerm/atoom) (2026-12-26). It has no port and no
  driver, and MCP changes fast: inside atoom every change of the protocol would
  need an atoom release. The price is a second place to look.
