# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Removed

- Server role: this bridge is now client-only. The `server` config directive, `ServerConfig`,
  and the `protocol.Server` wiring in `main.go` have been removed; a `server` line in
  `bridge.cfg` is now a config error rather than being silently accepted. To connect this
  bridge to a network, point a `client` entry at a Remote Bridge server such as
  `aun-filestored` or `remote-bridge-hub`.

### Added

- Per-network packet buffering: Econet packets destined for a remote network whose bridge
  connection is currently down are held for up to `remote_buffer_seconds` (default 10s,
  configurable in `bridge.cfg`) instead of being dropped immediately, and flushed in FIFO
  order once the connection is re-established.
- Retry deduplication keyed on (destination network/station, source network/station, port,
  control byte) — payload is excluded, so a retry with different payload bytes still
  supersedes the earlier attempt. While a route is down, a retry replaces the buffered copy
  and moves to the end of the queue; while a route is up, an exact retry arriving within the
  same window is suppressed instead of forwarded twice.
- TCP connection liveness detection: both ends of a Remote Bridge Protocol connection now
  exchange periodic PING/PONG heartbeats and close the connection if no traffic is received
  within a bounded window, detecting a silently dead peer without waiting for a failed
  read/write syscall.
- New `remote_buffer_seconds` configuration key.
- Remote Bridge Protocol upgraded to version 1.1 alongside the existing 1.0: `HELLO` now
  advertises every supported version (`1.1,1.0`, highest first) and the server negotiates the
  highest version common to both sides, echoing it in `CHALLENGE`; `VERSION_REJECT` now lists
  the server's full supported set. Purely additive — a 1.0-only peer negotiates down and is
  unaffected.
- New `ACK <net> <stn>` message (protocol 1.1+): once a packet relayed from a remote bridge is
  successfully delivered onto the local Econet wire (`TX_RESULT OK`), an `ACK` is sent back
  over the exact connection the triggering `SEND` arrived on, reporting the genuine hardware
  ack observed for that station. A received `ACK` is parsed and logged but not currently acted
  on further — this bridge has no local pending-transfer state to dispatch it to. Malformed
  `ACK` lines are tolerated (logged, connection left open), matching malformed-`SEND` handling.

### Fixed

- `Connection.Close()` could panic (`close of closed channel`) or double-run its cleanup if
  called concurrently from more than one goroutine (e.g. a write error and a read error
  racing each other); it is now idempotent via `sync.Once`.

### Changed

- README §2.4 clarified: the "no software dedup needed" claim covers physical link-layer
  reliability only; software retry deduplication has been added for the local → remote TCP
  hop (see new §5) to handle application-level retries during brief remote-link outages.
- The PING/PONG heartbeat (unreleased, added earlier alongside outage buffering) is now gated
  on the connection having negotiated protocol 1.1 or higher, instead of running
  unconditionally. Avoids ever sending `PING` to a genuine 1.0-only peer, which would just log
  it as an unknown message and never reply — previously risking a false-positive disconnect of
  an otherwise-healthy idle connection.
