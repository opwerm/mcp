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
- **Files.** Two or more servers give out or take files. A file goes by a
  one-time link and one `curl`, never through the model. The link is the
  credential, so a mistake in a copy of this code gives a file to a stranger.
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
- A file link is a random number whose hash the process remembers. Roads not
  taken:
  - *Signed links* need a key to keep and rotate, and one use still needs a
    list of the used ones; the list alone does both. The price: a restart ends
    every link, and the links belong to one process.
  - *Links of the storage vendor* work only for what already lies there, can be
    used many times, cannot be ended early, and give the storage's names to the
    caller.
  - *The bytes through the model* (base64 in a tool call) cost tokens for
    every few characters, fit only small files, and may arrive changed.
- A link's end decides when a transfer may start. What moves then may finish: a
  large file must not be cut after ten minutes of steady progress. That is a
  request that already runs, and an upload in parts whose first part arrived
  in time: each next part, in order, within a minute of the one before; a
  start from 0, a gap or an overlap gets the answer of any ended link. All of
  it ends an hour after the link's end, so nothing lives for days. What stalls
  is cut, and `Close` cuts everything.
- A download counts as whole when the server has written all of it to the
  connection. HTTP has no receipt, so a connection that breaks in the last
  buffers can use the link up; the caller then asks for a new one.
- A download that goes on may start anywhere within what was handed to the
  connection, the chunk that failed included: the caller's disk may hold part
  of it.
