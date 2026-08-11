# Go Piconet Remote Econet Bridge

This repository contains an implementation of a Remote Econet Bridge that connects a physical Econet network (via a **Piconet USB-serial device**) to remote subnets using the TCP-based **Remote Bridge Protocol (Version 1.0)**.

Unlike the AUN bridge which maps IP subnets to virtual nodes, this bridge works directly with real Acorn hardware, translating and routing physical wire-level Econet packets over the Internet to other remote AUN or Piconet bridges.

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
    TX <dst_stn> <dst_net> <flags> <port> <payload_base64>
    ```
2.  **Synchronous Command Execution:** To prevent command interleaving and serial line garbling, all serial transmissions are wrapped in a mutex (`serialMu`). The router writes the `TX` command to the serial port and waits on a synchronized channel for the board to reply with `TX_RESULT`.
3.  **Physical 4-way Handshake:** The board's firmware transmits a physical "scout" frame, waits for the target receiver to respond with a "scout ACK", transmits the "data" frame, and waits for the final "data ACK".
4.  **Hardware-Level ACKs & Reliability:** Because the physical ADF10/ADLC hardware handshakes with the receiver directly on the wire, link-layer delivery is guaranteed once a `TX_RESULT OK` is received. Unlike AUN UDP links, there is no need for software sequence numbers or deduplication logic for incoming traffic, as duplicate frames are naturally rejected by standard physical-layer Econet flow control.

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

## Codebase Structure

The application is structured into highly modular packages:

```
.
├── config/
│   ├── config.go       # Parses config files supporting "piconet_xxx", "server", and "client" directives.
│   └── config_test.go  # Validates configuration correctness.
├── bridge/
│   ├── connection.go   # TCP session handling, line parsing, and HMAC-SHA256 handshake.
│   ├── client.go       # Reconnecting TCP client connector.
│   ├── server.go       # Multi-client TCP server listener.
│   ├── router.go       # Piconet serial protocol transceiver and router.
│   ├── connection_test.go # Integration tests for TCP handshake and routing.
│   └── router_test.go  # Mocked tests verifying serial line parsing and packet bridging.
├── bridge.cfg          # Sample configuration file.
├── Makefile            # Project compilation targets.
└── main.go             # Entrypoint managing signal handling and initialization.
```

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

# Start a TCP listener for inbound remote connections (port, shared secret, networks we host)
server 9999 secretKey123 1

# Connect to other remote bridges (host:port, shared secret, networks they host)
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
      -p 8765:8765 \
      remote-bridge-piconet
    ```

---

## Testing Suite

A robust test suite is included to guarantee complete correctness of all configuration parsing, TCP protocols, and serial parsing, achieving broad test coverage without requiring physical hardware:

1.  **Configuration Verification (`config/config_test.go`):**
    *   Verifies correct mapping of `piconet_device`, `piconet_baud`, `local_net`, `bridge_station`, and `piconet_mode`.
    *   Validates parsing of servers and clients.
2.  **TCP Protocol Connection & Handshake (`bridge/connection_test.go`):**
    *   Uses duplex pipes (`net.Pipe()`) to mock a full TCP client-server session.
    *   Asserts mutual semantic-version handshaking, HMAC-SHA256 nonces, peer network registration, and packet transmission over TCP.
3.  **Serial Protocol Parser & Router (`bridge/router_test.go`):**
    *   Mocks remote TCP connections and serial lines.
    *   Simulates the board sending events: `RX_TRANSMIT`, `RX_BROADCAST`, `STATUS`, and `TX_RESULT`.
    *   Asserts that base64-encoded serial lines are decoded correctly, mapped, and bridged to corresponding TCP routes.

Run the test suite:
```bash
make test
```
