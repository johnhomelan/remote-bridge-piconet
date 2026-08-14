# Go Piconet Remote Econet Bridge

This repository contains an implementation of a Remote Econet Bridge that connects a physical Econet network (via a **Piconet USB-serial device**) to remote subnets using the TCP-based **Remote Bridge Protocol**, negotiating up to **Version 1.1**.

Unlike the AUN bridge which maps IP subnets to virtual nodes, this bridge works directly with real Acorn hardware, translating and routing physical wire-level Econet packets over the Internet to other remote AUN or Piconet bridges.

## Related projects

The Remote Bridge Protocol's wire-level implementation (TCP handshake, version negotiation, `SEND`/`ACK` framing, `PING`/`PONG` heartbeat) lives in a separate shared module, [johnhomelan/remote-bridge-protocol](https://github.com/johnhomelan/remote-bridge-protocol), which this bridge depends on rather than implementing itself. That module is the reconciled, canonical version of code that used to be copied independently into each of the three Remote Bridge Protocol implementations below; this repo's `bridge/router.go` is the Piconet-specific part that remains local.

Other implementations speaking the same protocol:
* [johnhomelan/remote-bridge-aun](https://github.com/johnhomelan/remote-bridge-aun) — bridges AUN-over-UDP clients using an IP-subnet routing model.
* [johnhomelan/remote-bridge-pieconet](https://github.com/johnhomelan/remote-bridge-pieconet) — a gateway linking PiEconetBridge's own UDP trunk protocol to the Remote Bridge Protocol, with NAT for colliding network numbers.

---

## Theory of Operation

The Go Piconet Remote Econet Bridge serves as an active, bidirectional router linking physical serial-over-USB Econet interfaces to remote bridges.

### 1. Packet Interception (Local Physical Econet $\rightarrow$ Remote TCP)
The bridge communicates with the physical Econet line through a **Piconet board** (comprising a Raspberry Pi Pico acting as a controller for an ADF10 Econet module / MC6854 ADLC chip).

#### Operation Modes & Traffic Filtering
The Piconet board operates in one of three modes, which controls how traffic is filtered:
*   **`STOP` Mode:** No events are generated.
*   **`LISTEN` Mode (Standard active routing):** The board's ADLC chip matches destination station IDs. The bridge sets the station number of the board (e.g., station `128`) using `SET_STATION 128`. The ADLC chip then filters traffic at the hardware layer, only raising interrupts and generating serial events for broadcast frames or frames targeting the bridge's local station number (e.g., standard 4-way handshakes routed through the bridge).
*   **`MONITOR` Mode (Promiscuous mode):** The board disables hardware address filtering and captures *every* frame received on the physical Econet line, regardless of its source or destination. 

#### Handling Local Packets
When a physical Econet frame is successfully captured, the board transmits it to our Go application over USB-serial as base64-encoded lines:
*   **Broadcasts (`RX_BROADCAST <base64>`):** Decoded into a raw Econet frame. The bridge identifies the source net/station and target port/control bytes and sends a `SEND` packet to all currently connected Remote Bridge TCP connections.
*   **Unicast Handshakes (`RX_TRANSMIT <scout_b64> <data_b64>` or `RX_IMMEDIATE <scout_b64> <data_b64>`):** The scout frame contains the network layer destination network. If the destination network matches a registered route in our TCP `routingTable`, the packet payload is forwarded via:
    ```
    SEND <dst_net> <dst_stn> <src_net> <src_stn> <port> <flags> <base64_data>
    ```

---

### 2. Packet Delivery (Remote TCP $\rightarrow$ Local Physical Econet)
When a `SEND` message is received from a remote TCP bridge, it is routed to `OnRemotePacket`:
1.  **Translating to Serial `TX` Command:** The bridge decodes the message, extracts the payload, and serializes it into a Piconet command:
    ```
    TX <dst_stn> <dst_net> <flags> <port> <payload_base64> <src_stn> <src_net>
    ```
    `src_stn`/`src_net` are the packet's *true* remote origin, as reported by the remote bridge in the `SEND` message — **not** this bridge's own configured station. This overrides the source address the Piconet board would otherwise stamp on the outgoing frame (its own configured `SET_STATION` value and network `0`) for this transmission only, so a physical station on our local Econet sees the packet as coming from where it actually originated, not from the bridge itself. See [Piconet Firmware Requirement](#piconet-firmware-requirement) below.
2.  **Synchronous Command Execution:** To prevent command interleaving and serial line garbling, all serial transmissions are wrapped in a mutex (`serialMu`). The router writes the `TX` command to the serial port and waits on a synchronized channel for the board to reply with `TX_RESULT`.
3.  **Physical 4-way Handshake:** The board's firmware transmits a physical "scout" frame, waits for the target receiver to respond with a "scout ACK", transmits the "data" frame, and waits for the final "data ACK".
4.  **Hardware-Level ACKs & Reliability:** Because the physical ADF10/ADLC hardware handshakes with the receiver directly on the wire, link-layer delivery is guaranteed once a `TX_RESULT OK` is received. Unlike AUN UDP links, there is no need for software sequence numbers or deduplication logic to protect against a frame being physically duplicated on the wire. This is about *physical link-layer* reliability only, though — it doesn't cover a station retrying an entire transaction because its own protocol timeout fired (e.g. because the *remote* bridge link is slow or briefly down). See [Outage Buffering, Retry Deduplication, and Connection Liveness](#5-outage-buffering-retry-deduplication-and-connection-liveness) below for how that case is handled in software.

---

### 3. Error Handling and Retransmission
If a local transmission fails (e.g., the target physical machine is offline or the line is congested), the board returns a `TX_RESULT` error such as `NO_SCOUT_ACK`, `NO_DATA_ACK`, or `LINE_JAMMED`.
*   **Exponential Backoff Retries:** To combat transient network congestion or collision, the Go router automatically initiates up to **5 retries** with exponential backoff starting at `300ms` (doubling up to `4.8s`).
*   **Graceful Recovery:** If the packet still cannot be delivered after 5 attempts, the failure is logged, and the packet is discarded.

---

### 4. Serial Port Configuration
*   **Baud Rate:** `115200`
*   **Data Bits:** 8, **Stop Bits:** 1, **Parity:** None (standard 8N1 serial over USB)
*   **Line Delimiter:** Reads are split by standard `\r\n` (CRLF), while commands are written with a trailing `\r` (CR) suffix as expected by the Raspberry Pi Pico firmware.
*   **Auto-Detection:** If `piconet_device` is not specified in the configuration file, the application scans active system ports for common USB-serial suffixes (e.g. `ttyACM*`, `ttyUSB*` on Linux, or `cu.usbmodem*` on macOS) and falls back to a list of standard paths.

---

### 5. Outage Buffering, Retry Deduplication, and Connection Liveness

The Remote Bridge Protocol TCP link between two bridges can go down (the remote process restarts, the network blips) or go silently dead (a pulled cable, a firewall dropping state without sending a `FIN`/`RST`). Three cooperating mechanisms handle this:

*   **Connection Liveness (Heartbeat):** Both ends of an established connection exchange a `PING`/`PONG` heartbeat every 3 seconds. If no line of any kind — `SEND`, `ACK`, `PING`, or `PONG` — has been received from the peer for 10 seconds, the connection is treated as dead and closed, which in turn triggers the client's reconnect loop. This detects a silently dead peer proactively, instead of waiting for a TCP read/write syscall to eventually fail. `PING`/`PONG` is gated on the connection having negotiated protocol **1.1** or higher (see [Protocol 1.1: Version Negotiation and the ACK Message](#6-protocol-11-version-negotiation-and-the-ack-message) below) — a 1.0-only peer never receives one, so it can't be mistaken for a dead connection just because it doesn't understand the extension.
*   **Outage Buffering:** When a local Econet frame is destined for a network whose remote bridge connection is currently down, it is *not* dropped immediately. Instead it is held in a short-lived per-network buffer for up to `remote_buffer_seconds` (default 10s, configurable — see below). The buffer is keyed by network number rather than by the underlying TCP connection, so it survives a reconnect (which always establishes a brand-new connection) — once the same network re-registers a route, any packets still within the window are delivered in the order they arrived. Packets older than the window when the route comes back are dropped rather than delivered late, since a stale reply is generally worse than none. Broadcasts are excluded from buffering: they are inherently best-effort and fan out to every connected bridge at once, so there is no single "down network" to hold them for.
*   **Retry Deduplication:** A local Econet station may retry an entire transaction if it doesn't get a reply within its own protocol timeout — independent of whether the physical link or the remote bridge link ever actually dropped anything. To avoid delivering the same logical request twice, packets are deduplicated on `(dest network, dest station, source network, source station, port, control byte)` — the control byte is treated as the closest equivalent of a sequence number for this purpose. The payload itself is **not** part of the key, so a retry with different payload bytes still supersedes the earlier attempt rather than being treated as unrelated. Behavior differs depending on whether the destination network's route is currently up or down:
    *   **Route down (buffering):** a retry replaces the currently-held packet for that key and moves to the end of the buffer, refreshing its position and TTL.
    *   **Route up (normal operation):** an exact retry arriving within the same window is suppressed — not forwarded a second time — rather than being buffered.

Configure the buffering/dedup window in `bridge.cfg`:
```ini
remote_buffer_seconds = 10
```
Setting it to `0` disables both buffering and deduplication.

---

### 6. Protocol 1.1: Version Negotiation and the ACK Message

The Remote Bridge Protocol is versioned. `HELLO` now advertises every version this bridge supports, highest first (currently `1.1,1.0`); the server picks the highest version common to both sides and echoes it in `CHALLENGE <nonce> <agreed_version>`. If there's no common version, the server replies `VERSION_REJECT <its supported versions>` and closes the connection. Protocol 1.1 is purely additive — a 1.0-only peer simply negotiates down to 1.0 and never sends or receives the messages below.

*   **`ACK <net> <stn>` (protocol 1.1+):** Real Econet traffic is acknowledged at the physical link layer — when a station receives a frame it sends back a hardware-level ack. Before 1.1, that ack was purely local: if the frame had been relayed onto this bridge's wire on behalf of a remote bridge (via `OnRemotePacket`), the destination station's genuine hardware ack (observed as `TX_RESULT OK`) was never reported back to whichever bridge originally sent the `SEND`. `ACK <net> <stn>` closes that gap: once a relayed packet is successfully delivered onto the local wire, this bridge sends `ACK <dstNet> <dstStn>` back over the exact same connection the triggering `SEND` arrived on. `<net> <stn>` are unsigned decimal integers identifying the station that was just delivered to — there's no payload and no correlation to a specific prior `SEND` by ID.
*   **Receiving `ACK`:** This bridge has no application layer of its own waiting on delivery confirmations (no file server, no block-transfer state machine) — a received `ACK` is parsed, logged, and otherwise not acted on. Malformed `ACK` lines (wrong field count, non-numeric fields) are logged and discarded without closing the connection, the same tolerance given to a malformed `SEND`.
*   **Single-hop only:** an `ACK` is never forwarded on to a third connection.

---

## Piconet Firmware Requirement

This bridge requires **Piconet firmware version `2.1.0` or greater**. As of writing, this version has not yet been merged upstream and is only available from the fork at [github.com/johnhomelan/piconet](https://github.com/johnhomelan/piconet) — check [github.com/jprayner/piconet](https://github.com/jprayner/piconet) (the upstream project) for whether it has since been merged there.

That release added support for overriding the source station and network on a per-packet basis via the `TX` command. Without it, every packet this bridge relays from a remote bridge onto the local physical Econet would be stamped with the bridge's own configured station (and network `0`) as its source, rather than the packet's true remote origin — breaking replies and confusing any station trying to identify who actually sent it.

On startup, `RouterEngine.Start()` queries the board with `STATUS` and checks the reported firmware version before doing anything else (see `bridge/version.go`). If the board is running an older firmware version, the bridge logs a descriptive error naming the missing feature, the version required, and where to fetch an update, then exits rather than running with broken source addressing.

---

## Codebase Structure

The application is structured into highly modular packages:

```
.
├── config/
│   ├── config.go       # Parses config files supporting "piconet_xxx" and "client" directives (this bridge is client-only).
│   └── config_test.go  # Validates configuration correctness.
├── bridge/
│   ├── router.go       # Piconet serial protocol transceiver and router.
│   ├── buffer.go       # Per-network outage buffering and retry deduplication.
│   ├── version.go      # Piconet firmware version gate (see Piconet Firmware Requirement above).
│   ├── version_test.go # Tests for firmware version parsing/comparison.
│   ├── buffer_test.go  # Tests for outage buffering and dedup semantics.
│   └── router_test.go  # Mocked tests verifying serial line parsing and packet bridging.
├── bridge.cfg          # Sample configuration file.
├── Makefile            # Project compilation targets.
└── main.go             # Entrypoint managing signal handling and initialization.
```

The TCP session handling itself — `Connection`, `Client` (line parsing, HMAC-SHA256 handshake, protocol version negotiation, and heartbeat) — lives in [johnhomelan/remote-bridge-protocol](https://github.com/johnhomelan/remote-bridge-protocol)'s `bridge` package, imported here under the `protocol` alias (`bridge/router.go`'s own package is also named `bridge`, hence the alias). This bridge is client-only: it never instantiates that package's `Server` type, so it never listens for incoming Remote Bridge connections — it only dials out to a Remote Bridge server such as `aun-filestored` or [remote-bridge-hub](https://github.com/johnhomelan/remote-bridge-hub).

---

## Building and Compiling

A comprehensive `Makefile` is provided to compile and cross-compile the bridge for multiple target router architectures:

### Prerequisites
* Go 1.18 or higher is required.

### Targets
*   **Compile Native Host:** `make build` (places binary in `build/remote-bridge-piconet`)
*   **Cross-Compile for Raspberry Pi (32-bit):** `make arm32`
*   **Cross-Compile for Raspberry Pi (64-bit):** `make arm64`
*   **Cross-Compile for MIPS routers:** `make mips` / `make mipsle` / `make mips64` / `make mips64le`
*   **Compile All Targets:** `make cross-compile`
*   **Create Debian Package (`.deb`):** `make deb` (outputs `build/remote-bridge-piconet_1.0.0-1_amd64.deb` containing a systemd service)
*   **Create RPM Package (`.rpm`):** `make rpm` (outputs `build/remote-bridge-piconet-1.0.0-1.x86_64.rpm` containing a systemd service)
*   **Create OpenWrt IPK Package (`.ipk`):** `make openwrt-ipk` (outputs `build/remote-bridge-piconet_1.0.0-1_mips.ipk` containing a procd init script)
*   **Create Synology SPK Packages (`.spk`):** `make syno-all` (outputs separate SPKs for `x86_64`, `arm64`, `armv7`, and `i686` under the `build/` directory)
*   **Clean build dir:** `make clean`

### OpenWrt Buildroot Integration
A standard OpenWrt package source Makefile is provided under the `openwrt/` directory. To integrate this bridge into your OpenWrt firmware build:
1. Copy the `openwrt/` folder to the `package/remote-bridge-piconet` directory of your OpenWrt SDK or buildroot.
2. Run `make menuconfig` and select `Network -> remote-bridge-piconet`.
3. Compile using `make package/remote-bridge-piconet/compile`.

### Synology DSM Package Integration
The `make syno-all` target builds fully compliant `.spk` package archives for Synology NAS and AP platforms. Each SPK includes:
*   A pre-compiled binary optimized for the selected CPU architecture.
*   A `start-stop-status` service daemon script conforming to Synology DSM service management standards.
*   A `conf/privilege` profile enabling correct privilege delegation (running as root for raw serial port / dialout permissions) on both DSM 6.x and DSM 7.x.

To install:
1. Copy the appropriate `.spk` for your CPU (e.g. `remote-bridge-piconet_1.0.0-1_x86_64.spk` for Intel/AMD, or `_arm64.spk` for Realtek ARMv8) to your local machine.
2. Open Synology DSM **Package Center**.
3. Click **Manual Install** and upload the package file.

---

## Configuration (`bridge.cfg`)

Define your network mappings, local serial parameters, and peer bridges in a `bridge.cfg` file:

```ini
# Serial parameters for the Piconet board
piconet_device = /dev/ttyACM0
piconet_baud = 115200
local_net = 1
bridge_station = 128
piconet_mode = LISTEN
remote_buffer_seconds = 10

# This bridge is client-only — it never listens for inbound connections. Connect to a
# Remote Bridge server such as aun-filestored or remote-bridge-hub (host:port, shared secret,
# networks they host):
client 192.168.1.100:9999 secretKey123 2
```

---

## Running the Bridge

Execute the bridge natively:
```bash
./build/remote-bridge-piconet -config bridge.cfg
```

### Docker Deployment
You can build and deploy the bridge inside a lightweight Docker container. A multi-stage `Dockerfile` is provided that runs unit tests, compiles a static Go binary, and bundles it inside a minimal Alpine container.

1.  **Build the Docker image:**
    ```bash
    docker build -t remote-bridge-piconet .
    ```

2.  **Run the Docker container:**
    Since the application communicates with physical hardware over USB-serial, you must expose the serial device (e.g. `/dev/ttyACM0`) to the container:
    ```bash
    docker run -d \
      --name econet-bridge \
      --device=/dev/ttyACM0:/dev/ttyACM0 \
      -v $(pwd)/bridge.cfg:/etc/remote-bridge-piconet/bridge.cfg:ro \
      remote-bridge-piconet
    ```
    No port mapping is needed — this bridge is client-only and never listens for inbound connections.

---

## Testing Suite

A robust test suite is included to guarantee complete correctness of all configuration parsing, TCP protocols, and serial parsing, achieving broad test coverage without requiring physical hardware:

1.  **Configuration Verification (`config/config_test.go`):**
    *   Verifies correct mapping of `piconet_device`, `piconet_baud`, `local_net`, `bridge_station`, and `piconet_mode`.
    *   Validates parsing of `client` entries, and that a `server` directive is rejected since this bridge is client-only.
2.  **Serial Protocol Parser & Router (`bridge/router_test.go`):**
    *   Mocks remote TCP connections and serial lines.
    *   Simulates the board sending events: `RX_TRANSMIT`, `RX_BROADCAST`, `STATUS`, and `TX_RESULT`.
    *   Asserts that base64-encoded serial lines are decoded correctly, mapped, and bridged to corresponding TCP routes.
    *   Covers buffering a packet when a destination network has no route, flushing buffered packets in order once the route is (re)registered — including via a brand-new connection object, as happens on reconnect — and dropping packets that outlive `remote_buffer_seconds`.
    *   Covers `ACK` being sent back over the originating connection after a successful delivery, suppressed on a connection that negotiated only 1.0, and never sent after a failed delivery.
3.  **Outage Buffering & Deduplication (`bridge/buffer_test.go`):**
    *   Exercises the `packetWindow` primitive directly: replacing a duplicate entry and moving it to the end of the queue, expiring stale entries, and flushing in FIFO order.
4.  **Piconet Firmware Version Gate (`bridge/version_test.go`):**
    *   Tests for firmware version parsing/comparison (see [Piconet Firmware Requirement](#piconet-firmware-requirement) above).

Handshake, protocol version negotiation, `ACK` relay framing, and `PING`/`PONG` heartbeat correctness are covered by [johnhomelan/remote-bridge-protocol](https://github.com/johnhomelan/remote-bridge-protocol)'s own test suite, not duplicated here.

Run the test suite:
```bash
make test
```
