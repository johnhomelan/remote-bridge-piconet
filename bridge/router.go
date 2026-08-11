package bridge

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"remote-bridge-piconet/config"

	"go.bug.st/serial"
)

type RouterEngine struct {
	mu           sync.RWMutex
	config       *config.Config
	connections  []*Connection
	routingTable map[int]*Connection // network -> TCP connection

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
		routingTable: make(map[int]*Connection),
		stopChan:     make(chan struct{}),
		statusChan:   make(chan string, 10),
		txResultChan: make(chan string, 10),
	}
}

func (r *RouterEngine) RegisterRemoteNetworks(conn *Connection, nets []int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, n := range nets {
		r.routingTable[n] = conn
		log.Printf("Router: Network %d registered via RemoteBridge connection", n)
	}
	r.connections = append(r.connections, conn)
}

func (r *RouterEngine) UnregisterRemoteNetworks(conn *Connection) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Remove from routing table
	for n, c := range r.routingTable {
		if c == conn {
			delete(r.routingTable, n)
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

	// In monitor mode, we forward packets that are destined for a remote network
	r.mu.RLock()
	remoteConn, exists := r.routingTable[toNet]
	r.mu.RUnlock()

	if exists {
		log.Printf("Router [MONITOR]: Bridging physical packet (%d.%d -> %d.%d) to remote TCP bridge", srcNet, srcStn, toNet, toStn)
		remoteConn.SendPacket(toNet, toStn, srcNet, srcStn, port, ctrl, payload)
	}
}

func (r *RouterEngine) handleBroadcastFrame(frame []byte) {
	if len(frame) < 6 {
		return
	}
	toStn := int(frame[0])    // usually 255
	toNet := int(frame[1])    // usually 255
	srcStn := int(frame[2])
	srcNet := int(frame[3])
	ctrl := int(frame[4])
	port := int(frame[5])
	payload := frame[6:]

	// Broadcasts go to all connected bridges
	r.mu.RLock()
	conns := make([]*Connection, len(r.connections))
	copy(conns, r.connections)
	r.mu.RUnlock()

	log.Printf("Router [BROADCAST]: Bridging physical broadcast from %d.%d to %d remote networks", srcNet, srcStn, len(conns))
	for _, conn := range conns {
		conn.SendPacket(toNet, toStn, srcNet, srcStn, port, ctrl, payload)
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

	r.mu.RLock()
	remoteConn, exists := r.routingTable[toNet]
	r.mu.RUnlock()

	if exists {
		log.Printf("Router: Bridging physical packet (%d.%d -> %d.%d) to remote TCP bridge", srcNet, srcStn, toNet, toStn)
		remoteConn.SendPacket(toNet, toStn, srcNet, srcStn, port, ctrl, payload)
	} else {
		log.Printf("Router: No remote route for network %d. Dropping packet.", toNet)
	}
}

// OnRemotePacket is called when a packet is received from a remote TCP bridge.
// It transmits the packet onto our physical Econet network via the serial port.
func (r *RouterEngine) OnRemotePacket(dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte) {
	log.Printf("Router: Inbound remote packet (%d.%d -> %d.%d) destined for local network", srcNet, srcStn, dstNet, dstStn)

	// Since we are sending to the local network, we transmit it over serial
	// We'll perform up to 5 retries if the transmission fails (e.g. busy line or timeout)
	maxRetries := 5
	backoff := 300 * time.Millisecond

	for attempt := 1; attempt <= maxRetries; attempt++ {
		err := r.transmitPacket(dstStn, dstNet, flags, port, data)
		if err == nil {
			log.Printf("Router: Successfully transmitted packet (%d.%d -> %d.%d) on local network (attempt %d)", srcNet, srcStn, dstNet, dstStn, attempt)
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

func (r *RouterEngine) transmitPacket(station, network, control, port int, data []byte) error {
	r.serialMu.Lock()
	defer r.serialMu.Unlock()

	// Clear TX result channel
	for len(r.txResultChan) > 0 {
		<-r.txResultChan
	}

	// Format base64 data
	b64Data := base64.StdEncoding.EncodeToString(data)
	cmd := fmt.Sprintf("TX %d %d %d %d %s", station, network, control, port, b64Data)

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
