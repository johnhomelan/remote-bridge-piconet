package bridge

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	protocol "github.com/johnhomelan/remote-bridge-protocol/bridge"
	"go.bug.st/serial"

	"remote-bridge-piconet/config"
)

type RouterEngine struct {
	mu           sync.RWMutex
	config       *config.Config
	connections  []*protocol.Connection
	routingTable map[int]*protocol.Connection // network -> TCP connection

	// windows holds per-destination-network packet buffering/dedup state, keyed by network
	// number (not *protocol.Connection) so it survives client.go's reconnectLoop constructing a brand
	// new *protocol.Connection on every reconnect attempt.
	windows   map[int]*packetWindow
	bufferTTL time.Duration

	serialPort serial.Port
	serialMu   sync.Mutex
	stopChan   chan struct{}

	// Channels for sync commands over serial
	statusChan   chan string
	txResultChan chan string
}

func NewRouterEngine(cfg *config.Config) *RouterEngine {
	return &RouterEngine{
		config:       cfg,
		routingTable: make(map[int]*protocol.Connection),
		windows:      make(map[int]*packetWindow),
		bufferTTL:    time.Duration(cfg.RemoteBufferSeconds) * time.Second,
		stopChan:     make(chan struct{}),
		statusChan:   make(chan string, 10),
		txResultChan: make(chan string, 10),
	}
}

// windowForLocked returns (creating if absent) the packetWindow for net. Callers must already
// hold r.mu for writing, since sync.RWMutex is not reentrant and this may insert into
// r.windows.
func (r *RouterEngine) windowForLocked(network int) *packetWindow {
	w, ok := r.windows[network]
	if !ok {
		w = newPacketWindow(r.bufferTTL)
		r.windows[network] = w
	}
	return w
}

// windowFor is the self-locking counterpart of windowForLocked, for callers that don't
// already hold r.mu. It takes RLock first so the common case (window already exists) matches
// the existing RLock-heavy hot path in routeOrBuffer.
func (r *RouterEngine) windowFor(network int) *packetWindow {
	r.mu.RLock()
	w, ok := r.windows[network]
	r.mu.RUnlock()
	if ok {
		return w
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	return r.windowForLocked(network)
}

func (r *RouterEngine) RegisterRemoteNetworks(conn *protocol.Connection, nets []int) {
	now := time.Now()

	type flushJob struct {
		net  int
		pkts []*bufferedPacket
	}
	var jobs []flushJob

	r.mu.Lock()
	for _, n := range nets {
		r.routingTable[n] = conn
		if pkts := r.windowForLocked(n).flush(now); len(pkts) > 0 {
			jobs = append(jobs, flushJob{net: n, pkts: pkts})
		}
		log.Printf("Router: Network %d registered via RemoteBridge connection", n)
	}
	r.connections = append(r.connections, conn)
	r.mu.Unlock()

	// Deliver flushed packets outside the lock: SendPacket does a channel send and can call
	// Close() (e.g. if the writer buffer is full), neither of which should happen while
	// holding r.mu.
	for _, job := range jobs {
		for _, pkt := range job.pkts {
			log.Printf("Router: Flushing buffered packet (%d.%d -> %d.%d, ctrl=%d) queued %v ago for now-restored network %d",
				pkt.key.srcNet, pkt.key.srcStn, pkt.key.dstNet, pkt.key.dstStn, pkt.key.ctrl,
				now.Sub(pkt.queuedAt).Round(time.Millisecond), job.net)
			conn.SendPacket(pkt.key.dstNet, pkt.key.dstStn, pkt.key.srcNet, pkt.key.srcStn, pkt.key.port, pkt.key.ctrl, pkt.data, nil)
		}
	}
}

func (r *RouterEngine) UnregisterRemoteNetworks(conn *protocol.Connection) {
	r.mu.Lock()

	// Remove from routing table
	var downed []int
	for n, c := range r.routingTable {
		if c == conn {
			delete(r.routingTable, n)
			downed = append(downed, n)
			log.Printf("Router: Network %d unregistered (connection closed)", n)
		}
	}

	// Remove from connections list
	for i, c := range r.connections {
		if c == conn {
			r.connections = append(r.connections[:i], r.connections[i+1:]...)
			break
		}
	}

	var wins []*packetWindow
	for _, n := range downed {
		wins = append(wins, r.windowForLocked(n))
	}
	r.mu.Unlock()

	// Drop any "recently forwarded" bookkeeping left over from up-state dedup so a later
	// flush() (once the network reconnects) can't mistake it for a genuinely pending packet.
	for _, w := range wins {
		w.clear()
	}
}

// Start opens the serial port, registers listeners, and initializes the Pico board
func (r *RouterEngine) Start() error {
	portPath := r.config.PiconetDevice
	if portPath == "" {
		detected, err := r.autoDetectDevice()
		if err != nil {
			log.Printf("Router: USB auto-detect failed: %v. Trying default list...", err)
			detected = r.fallbackDetectDevice()
		}
		portPath = detected
	}

	log.Printf("Router: Opening serial port %s at %d baud...", portPath, r.config.PiconetBaud)
	mode := &serial.Mode{
		BaudRate: r.config.PiconetBaud,
	}
	port, err := serial.Open(portPath, mode)
	if err != nil {
		return fmt.Errorf("failed to open serial port %s: %v", portPath, err)
	}
	r.serialPort = port

	// Start serial read loop
	go r.serialReadLoop()
	go r.bufferSweepLoop()

	// Initialize the board
	if err := r.initBoard(); err != nil {
		r.serialPort.Close()
		return fmt.Errorf("failed to initialize Piconet board: %v", err)
	}

	return nil
}

func (r *RouterEngine) Stop() {
	close(r.stopChan)
	if r.serialPort != nil {
		// Set board mode to STOP first (be nice to hardware)
		r.writeSerial("SET_MODE STOP")
		r.serialPort.Close()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.connections {
		c.Close()
	}
}

// initBoard runs the initialization commands on the board
func (r *RouterEngine) initBoard() error {
	// 1. Query status to verify connectivity
	log.Println("Router: Querying board status...")
	status, err := r.queryStatus()
	if err != nil {
		return fmt.Errorf("failed to get board status: %v", err)
	}
	log.Printf("Router: Board reports status: %s", status)

	if err := checkFirmwareVersion(status); err != nil {
		return err
	}

	// 2. Set the Econet Station ID
	log.Printf("Router: Setting Econet station to %d...", r.config.BridgeStation)
	if err := r.sendCmdAndVerifyOK(fmt.Sprintf("SET_STATION %d", r.config.BridgeStation)); err != nil {
		return fmt.Errorf("failed to set station: %v", err)
	}

	// 3. Set the Mode (LISTEN or MONITOR)
	log.Printf("Router: Setting operating mode to %s...", r.config.PiconetMode)
	if err := r.sendCmdAndVerifyOK(fmt.Sprintf("SET_MODE %s", r.config.PiconetMode)); err != nil {
		return fmt.Errorf("failed to set mode: %v", err)
	}

	log.Println("Router: Piconet board successfully initialized!")
	return nil
}

func (r *RouterEngine) queryStatus() (string, error) {
	r.serialMu.Lock()
	defer r.serialMu.Unlock()

	// Clear channels
	for len(r.statusChan) > 0 {
		<-r.statusChan
	}

	if err := r.writeSerial("STATUS"); err != nil {
		return "", err
	}

	select {
	case status := <-r.statusChan:
		return status, nil
	case <-time.After(5 * time.Second):
		return "", fmt.Errorf("timeout waiting for STATUS response")
	}
}

func (r *RouterEngine) sendCmdAndVerifyOK(cmd string) error {
	r.serialMu.Lock()
	defer r.serialMu.Unlock()

	// Use status for SET_STATION and SET_MODE as they return STATUS in response
	for len(r.statusChan) > 0 {
		<-r.statusChan
	}

	if err := r.writeSerial(cmd); err != nil {
		return err
	}

	// Wait for STATUS event which indicates command completion
	select {
	case <-r.statusChan:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("timeout waiting for board response to '%s'", cmd)
	}
}

// writeSerial writes a string terminated by \r to the serial port
func (r *RouterEngine) writeSerial(msg string) error {
	_, err := r.serialPort.Write([]byte(msg + "\r"))
	return err
}

// bufferSweepLoop periodically expires stale buffered packets for networks that never come
// back, so memory doesn't accumulate indefinitely across many failed reconnect cycles. This is
// purely a hygiene mechanism - correctness doesn't depend on its cadence, since flush()
// independently re-checks TTL at the moment of any real flush.
func (r *RouterEngine) bufferSweepLoop() {
	if r.bufferTTL <= 0 {
		return // buffering effectively disabled; nothing to sweep, and NewTicker requires > 0
	}
	ticker := time.NewTicker(r.bufferTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			r.mu.RLock()
			wins := make([]*packetWindow, 0, len(r.windows))
			for _, w := range r.windows {
				wins = append(wins, w)
			}
			r.mu.RUnlock()

			now := time.Now()
			for _, w := range wins {
				w.expire(now)
			}
		case <-r.stopChan:
			return
		}
	}
}

func (r *RouterEngine) serialReadLoop() {
	reader := bufio.NewReader(r.serialPort)

	for {
		select {
		case <-r.stopChan:
			return
		default:
		}

		line, err := reader.ReadString('\n')
		if err != nil {
			select {
			case <-r.stopChan:
				return
			default:
				log.Printf("Router: Serial read error: %v. Retrying...", err)
				time.Sleep(1 * time.Second)
				continue
			}
		}

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		r.parseSerialLine(line)
	}
}

func (r *RouterEngine) parseSerialLine(line string) {
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return
	}

	switch strings.ToUpper(parts[0]) {
	case "STATUS":
		// STATUS <firmwareVersion> <econetStation> <statusRegister1> <boardState>
		select {
		case r.statusChan <- line:
		default:
		}

	case "TX_RESULT":
		// TX_RESULT <result>
		select {
		case r.txResultChan <- line:
		default:
		}

	case "ERROR":
		log.Printf("Router: Board reported error: %s", line)

	case "MONITOR":
		// MONITOR <base64_data>
		if len(parts) < 2 {
			log.Printf("Router: Invalid MONITOR format: %s", line)
			return
		}
		data, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			log.Printf("Router: Failed to decode MONITOR base64: %v", err)
			return
		}
		r.handleMonitorFrame(data)

	case "RX_BROADCAST":
		// RX_BROADCAST <base64_data>
		if len(parts) < 2 {
			log.Printf("Router: Invalid RX_BROADCAST format: %s", line)
			return
		}
		data, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			log.Printf("Router: Failed to decode RX_BROADCAST base64: %v", err)
			return
		}
		r.handleBroadcastFrame(data)

	case "RX_IMMEDIATE":
		// RX_IMMEDIATE <scout_base64> <data_base64>
		if len(parts) < 3 {
			log.Printf("Router: Invalid RX_IMMEDIATE format: %s", line)
			return
		}
		scout, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			log.Printf("Router: Failed to decode RX_IMMEDIATE scout: %v", err)
			return
		}
		payload, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			log.Printf("Router: Failed to decode RX_IMMEDIATE payload: %v", err)
			return
		}
		r.handleRxFrame(scout, payload)

	case "RX_TRANSMIT":
		// RX_TRANSMIT <scout_base64> <data_base64>
		if len(parts) < 3 {
			log.Printf("Router: Invalid RX_TRANSMIT format: %s", line)
			return
		}
		scout, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			log.Printf("Router: Failed to decode RX_TRANSMIT scout: %v", err)
			return
		}
		payload, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			log.Printf("Router: Failed to decode RX_TRANSMIT payload: %v", err)
			return
		}
		r.handleRxFrame(scout, payload)

	default:
		// Log unhandled lines for debugging
		log.Printf("Router: Received unknown line from board: %s", line)
	}
}

func (r *RouterEngine) handleMonitorFrame(frame []byte) {
	if len(frame) < 6 {
		return
	}
	toStn := int(frame[0])
	toNet := int(frame[1])
	srcStn := int(frame[2])
	srcNet := int(frame[3])
	ctrl := int(frame[4])
	port := int(frame[5])
	payload := frame[6:]

	// In monitor mode, we forward packets that are destined for a remote network. Unlike
	// handleRxFrame, srcNet==0 is intentionally NOT rewritten to r.config.LocalNet here -
	// that is a pre-existing difference between the two paths, left untouched.
	r.routeOrBuffer("Router [MONITOR]", toStn, toNet, srcStn, srcNet, ctrl, port, payload)
}

func (r *RouterEngine) handleBroadcastFrame(frame []byte) {
	if len(frame) < 6 {
		return
	}
	toStn := int(frame[0]) // usually 255
	toNet := int(frame[1]) // usually 255
	srcStn := int(frame[2])
	srcNet := int(frame[3])
	ctrl := int(frame[4])
	port := int(frame[5])
	payload := frame[6:]

	// Broadcasts go to all connected bridges
	r.mu.RLock()
	conns := make([]*protocol.Connection, len(r.connections))
	copy(conns, r.connections)
	r.mu.RUnlock()

	log.Printf("Router [BROADCAST]: Bridging physical broadcast from %d.%d to %d remote networks", srcNet, srcStn, len(conns))
	for _, conn := range conns {
		conn.SendPacket(toNet, toStn, srcNet, srcStn, port, ctrl, payload, nil)
	}
}

func (r *RouterEngine) handleRxFrame(scout, payload []byte) {
	if len(scout) < 6 {
		return
	}
	toStn := int(scout[0])
	toNet := int(scout[1])
	srcStn := int(scout[2])
	srcNet := int(scout[3])
	ctrl := int(scout[4])
	port := int(scout[5])

	// If source network is 0, rewrite it to our local_net configuration
	if srcNet == 0 {
		srcNet = r.config.LocalNet
	}

	r.routeOrBuffer("Router", toStn, toNet, srcStn, srcNet, ctrl, port, payload)
}

// routeOrBuffer implements the shared local-Econet -> remote-TCP policy for unicast traffic
// (both LISTEN-mode RX_TRANSMIT/RX_IMMEDIATE and MONITOR-mode captures): if toNet currently
// has a live route, forward immediately unless this is an exact retry (same key) already
// forwarded within the last bufferTTL, in which case it is suppressed. If toNet has no route,
// the packet is held in that network's packetWindow - replacing any earlier held copy of the
// same key and refreshing its position/timestamp - so a reconnect within bufferTTL can still
// deliver it. Broadcasts (handleBroadcastFrame) deliberately do not go through this path: they
// are inherently best-effort and fan out to every connected bridge at once, so there is no
// single "down network" to buffer against.
func (r *RouterEngine) routeOrBuffer(logPrefix string, toStn, toNet, srcStn, srcNet, ctrl, port int, payload []byte) {
	key := packetKey{dstNet: toNet, dstStn: toStn, srcNet: srcNet, srcStn: srcStn, port: port, ctrl: ctrl}
	win := r.windowFor(toNet)

	r.mu.RLock()
	remoteConn, exists := r.routingTable[toNet]
	r.mu.RUnlock()

	wasDuplicate := win.insert(time.Now(), key, payload)

	if !exists {
		log.Printf("%s: No remote route for network %d yet. Buffering packet (%d.%d -> %d.%d, ctrl=%d) for up to %v.",
			logPrefix, toNet, srcNet, srcStn, toNet, toStn, ctrl, r.bufferTTL)
		return
	}
	if wasDuplicate {
		log.Printf("%s: Suppressing duplicate retry (%d.%d -> %d.%d, ctrl=%d) already forwarded within the last %v",
			logPrefix, srcNet, srcStn, toNet, toStn, ctrl, r.bufferTTL)
		return
	}

	log.Printf("%s: Bridging physical packet (%d.%d -> %d.%d) to remote TCP bridge", logPrefix, srcNet, srcStn, toNet, toStn)
	remoteConn.SendPacket(toNet, toStn, srcNet, srcStn, port, ctrl, payload, nil)
}

// OnRemotePacket is called when a packet is received from a remote TCP bridge.
// It transmits the packet onto our physical Econet network via the serial port. conn is the
// *protocol.Connection the triggering SEND arrived on - once delivery succeeds (a genuine hardware-level
// ack from the destination station, observed via TX_RESULT OK), an ACK is relayed back over
// that same connection (protocol 1.1+; see Connection.SendAck).
func (r *RouterEngine) OnRemotePacket(conn *protocol.Connection, dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte, seq *int) {
	log.Printf("Router: Inbound remote packet (%d.%d -> %d.%d) destined for local network", srcNet, srcStn, dstNet, dstStn)

	// Since we are sending to the local network, we transmit it over serial
	// We'll perform up to 5 retries if the transmission fails (e.g. busy line or timeout)
	maxRetries := 5
	backoff := 300 * time.Millisecond

	for attempt := 1; attempt <= maxRetries; attempt++ {
		err := r.transmitPacket(dstStn, dstNet, srcStn, srcNet, flags, port, data)
		if err == nil {
			log.Printf("Router: Successfully transmitted packet (%d.%d -> %d.%d) on local network (attempt %d)", srcNet, srcStn, dstNet, dstStn, attempt)
			// Echo the originating peer's own sequence number back
			// unchanged (protocol 1.2+; nil on a 1.0/1.1 connection or if
			// the peer had none to offer) - never substitute a
			// locally-generated one.
			conn.SendAck(dstNet, dstStn, seq)
			return
		}

		log.Printf("Router: Transmission failure (%d.%d -> %d.%d) on attempt %d: %v", srcNet, srcStn, dstNet, dstStn, attempt, err)
		if attempt < maxRetries {
			time.Sleep(backoff)
			backoff *= 2 // exponential backoff
		}
	}

	log.Printf("Router: ERROR: Failed to deliver remote packet (%d.%d -> %d.%d) after %d attempts", srcNet, srcStn, dstNet, dstStn, maxRetries)
}

// OnRemoteAck handles an ACK <net> <stn> line received from a RemoteBridge
// peer (protocol 1.1+): a real Econet-level ack relayed here because some
// pending-transfer state on this instance might be waiting for it. This
// bridge has no per-station ack state of its own to dispatch it to - the
// serial protocol's own TX_RESULT already tells OnRemotePacket directly
// whether a transmission it made succeeded, independent of this - so
// accepting and logging it is the full extent of conformance required,
// and it is never forwarded onward to another connection (relaying is
// single-hop only).
func (r *RouterEngine) OnRemoteAck(ackNet, ackStn int, seq *int) {
	log.Printf("Router: Received ACK %d %d (seq %s) relayed from RemoteBridge peer", ackNet, ackStn, formatSeq(seq))
}

// formatSeq renders a possibly-nil protocol 1.2+ sequence number for logging.
func formatSeq(seq *int) string {
	if seq == nil {
		return "none"
	}
	return strconv.Itoa(*seq)
}

func (r *RouterEngine) transmitPacket(station, network, srcStation, srcNetwork, control, port int, data []byte) error {
	r.serialMu.Lock()
	defer r.serialMu.Unlock()

	// Clear TX result channel
	for len(r.txResultChan) > 0 {
		<-r.txResultChan
	}

	// Format base64 data. srcStation/srcNetwork override the board's configured station for
	// this transmission only, so the packet appears on the physical wire as originating from
	// its true remote source rather than from the bridge itself (requires Piconet firmware
	// requiredPiconetVersion or greater, checked in initBoard).
	b64Data := base64.StdEncoding.EncodeToString(data)
	cmd := fmt.Sprintf("TX %d %d %d %d %s %d %d", station, network, control, port, b64Data, srcStation, srcNetwork)

	if err := r.writeSerial(cmd); err != nil {
		return fmt.Errorf("write error: %v", err)
	}

	// Wait for TX_RESULT response
	select {
	case resLine := <-r.txResultChan:
		parts := strings.Fields(resLine)
		if len(parts) >= 2 && strings.ToUpper(parts[1]) == "OK" {
			return nil
		}
		return fmt.Errorf("board transmit error: %s", resLine)
	case <-time.After(15 * time.Second):
		return fmt.Errorf("timeout waiting for TX_RESULT")
	}
}

// autoDetectDevice attempts to autodetect the Raspberry Pi Pico based on USB VID/PID
func (r *RouterEngine) autoDetectDevice() (string, error) {
	// Try a few default linux / macOS locations first before giving up
	ports, err := serial.GetPortsList()
	if err != nil {
		return "", err
	}

	// Look for standard USB serial/Pico names
	for _, p := range ports {
		pLower := strings.ToLower(p)
		if strings.Contains(pLower, "ttyacm") || strings.Contains(pLower, "ttyusb") || strings.Contains(pLower, "cu.usbmodem") {
			return p, nil
		}
	}

	return "", fmt.Errorf("no standard usb serial devices found")
}

func (r *RouterEngine) fallbackDetectDevice() string {
	// Fallback guesses
	guesses := []string{
		"/dev/ttyACM0",
		"/dev/ttyACM1",
		"/dev/ttyUSB0",
		"/dev/ttyUSB1",
	}
	for _, g := range guesses {
		if _, err := serial.Open(g, &serial.Mode{BaudRate: 115200}); err == nil {
			return g
		}
	}
	return "/dev/ttyACM0" // absolute fallback
}
