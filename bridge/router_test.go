package bridge

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	protocol "github.com/johnhomelan/remote-bridge-protocol/bridge"
	"go.bug.st/serial"

	"remote-bridge-piconet/config"
)

type dummyConn struct {
	net.Conn
}

func (d *dummyConn) Close() error {
	return nil
}

// mockSerialPort is a minimal serial.Port implementation that records what was written
// to it, so tests can assert on the exact command sent to the board without real hardware.
type mockSerialPort struct {
	mu      sync.Mutex
	written []string
	onWrite func(written string)
}

func (m *mockSerialPort) lastWritten() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.written) == 0 {
		return ""
	}
	return m.written[len(m.written)-1]
}

func (m *mockSerialPort) SetMode(mode *serial.Mode) error { return nil }
func (m *mockSerialPort) Read(p []byte) (int, error) {
	return 0, io.EOF
}
func (m *mockSerialPort) Write(p []byte) (int, error) {
	m.mu.Lock()
	m.written = append(m.written, string(p))
	onWrite := m.onWrite
	m.mu.Unlock()
	if onWrite != nil {
		onWrite(string(p))
	}
	return len(p), nil
}
func (m *mockSerialPort) Drain() error             { return nil }
func (m *mockSerialPort) ResetInputBuffer() error  { return nil }
func (m *mockSerialPort) ResetOutputBuffer() error { return nil }
func (m *mockSerialPort) SetDTR(dtr bool) error    { return nil }
func (m *mockSerialPort) SetRTS(rts bool) error    { return nil }
func (m *mockSerialPort) GetModemStatusBits() (*serial.ModemStatusBits, error) {
	return &serial.ModemStatusBits{}, nil
}
func (m *mockSerialPort) SetReadTimeout(t time.Duration) error { return nil }
func (m *mockSerialPort) Close() error                         { return nil }
func (m *mockSerialPort) Break(time.Duration) error            { return nil }

func TestRouterEngineSerialLineParsing(t *testing.T) {
	cfg := &config.Config{
		LocalNet:      1,
		BridgeStation: 128,
		PiconetMode:   "LISTEN",
	}

	router := NewRouterEngine(cfg)

	// Create a mock remote bridge connection
	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	mockRouter := newMockRouter()
	conn := protocol.NewConnection(cliConn, "secret", []int{2}, mockRouter)
	go conn.RunWriter()

	// Register remote network 2 via our connection
	router.RegisterRemoteNetworks(conn, []int{2})

	// 1. Test RX_TRANSMIT parsing & bridging
	// Scout bytes: destStation=128, destNet=2, srcStation=10, srcNet=1, control=143, port=99
	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	payloadBytes := []byte("Hello physical world!")

	scoutB64 := base64.StdEncoding.EncodeToString(scoutBytes)
	payloadB64 := base64.StdEncoding.EncodeToString(payloadBytes)

	// Format line as board would output: RX_TRANSMIT <scout_b64> <payload_b64>
	rxLine := fmt.Sprintf("RX_TRANSMIT %s %s", scoutB64, payloadB64)

	// Start reading on the mock server connection to capture the SEND packet
	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	// Parse the serial line
	router.parseSerialLine(rxLine)

	// Verify that the SEND packet was transmitted on the remote TCP connection
	select {
	case msg := <-receivedChan:
		// Expected: SEND 2 128 1 10 99 143 SGVsbG8gcGh5c2ljYWwgd29ybGQh
		if !bytes.Contains([]byte(msg), []byte("SEND 2 128 1 10 99 143")) {
			t.Errorf("Unexpected SEND packet on TCP: %s", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Timeout waiting for bridged TCP packet")
	}

	// 2. Test RX_BROADCAST parsing & bridging
	// Broadcast bytes: destStation=255, destNet=255, srcStation=10, srcNet=1, control=143, port=99, payload...
	broadcastBytes := []byte{255, 255, 10, 1, 143, 99, 'B', 'r', 'o', 'a', 'd', 'c', 'a', 's', 't'}
	broadcastB64 := base64.StdEncoding.EncodeToString(broadcastBytes)
	broadcastLine := fmt.Sprintf("RX_BROADCAST %s", broadcastB64)

	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.parseSerialLine(broadcastLine)

	select {
	case msg := <-receivedChan:
		// Expected: SEND 255 255 1 10 99 143 QnJvYWRjYXN0
		if !bytes.Contains([]byte(msg), []byte("SEND 255 255 1 10 99 143")) {
			t.Errorf("Unexpected SEND broadcast packet on TCP: %s", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Timeout waiting for bridged broadcast packet")
	}

	// 3. Test STATUS channel routing
	statusLine := "STATUS 1.0.0 128 C0 1"
	go func() {
		router.parseSerialLine(statusLine)
	}()

	select {
	case res := <-router.statusChan:
		if res != statusLine {
			t.Errorf("Expected status line, got %s", res)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Timeout waiting for STATUS on channel")
	}

	// 4. Test TX_RESULT channel routing
	txResultLine := "TX_RESULT OK"
	go func() {
		router.parseSerialLine(txResultLine)
	}()

	select {
	case res := <-router.txResultChan:
		if res != txResultLine {
			t.Errorf("Expected txResult line, got %s", res)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Timeout waiting for TX_RESULT on channel")
	}
}

func TestTransmitPacketIncludesSourceStationAndNetworkOverride(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	// Destination station=200, network=2; source station=10, network=1 (the packet's true
	// remote origin, distinct from this bridge's own configured station).
	err := router.transmitPacket(200, 2, 10, 1, 143, 99, []byte("hello"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := "TX 200 2 143 99 aGVsbG8= 10 1\r"
	if got := mockPort.lastWritten(); got != want {
		t.Errorf("unexpected TX command written to board:\n got:  %q\n want: %q", got, want)
	}
}

func TestHandleRxFrameBuffersWhenNoRoute(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	// No route registered for network 2.
	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	payloadBytes := []byte("buffer me")
	rxLine := fmt.Sprintf("RX_TRANSMIT %s %s",
		base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString(payloadBytes))

	router.parseSerialLine(rxLine)

	pkts := router.windowFor(2).flush(time.Now())
	if len(pkts) != 1 {
		t.Fatalf("expected 1 buffered packet for network 2, got %d", len(pkts))
	}
	if !bytes.Equal(pkts[0].data, payloadBytes) {
		t.Errorf("expected buffered payload %q, got %q", payloadBytes, pkts[0].data)
	}
	wantKey := packetKey{dstNet: 2, dstStn: 128, srcNet: 1, srcStn: 10, port: 99, ctrl: 143}
	if pkts[0].key != wantKey {
		t.Errorf("expected buffered key %+v, got %+v", wantKey, pkts[0].key)
	}
}

func TestHandleRxFrameDedupesRetryWhileBuffering(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	rxLine := func(payload string) string {
		return fmt.Sprintf("RX_TRANSMIT %s %s",
			base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString([]byte(payload)))
	}

	router.parseSerialLine(rxLine("first attempt"))
	router.parseSerialLine(rxLine("retry with new data"))

	pkts := router.windowFor(2).flush(time.Now())
	if len(pkts) != 1 {
		t.Fatalf("expected retry to replace the buffered entry (1 total), got %d", len(pkts))
	}
	if string(pkts[0].data) != "retry with new data" {
		t.Errorf("expected buffered payload to be the latest retry, got %q", pkts[0].data)
	}
}

func TestHandleRxFrameSuppressesDuplicateWhileRouteUp(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	conn := protocol.NewConnection(cliConn, "secret", []int{2}, newMockRouter())
	go conn.RunWriter()
	router.RegisterRemoteNetworks(conn, []int{2})

	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	payloadBytes := []byte("hello")
	rxLine := fmt.Sprintf("RX_TRANSMIT %s %s",
		base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString(payloadBytes))

	// First delivery should go out over the TCP pipe.
	firstChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			firstChan <- string(buf[:n])
		}
	}()
	router.parseSerialLine(rxLine)
	select {
	case msg := <-firstChan:
		if !bytes.Contains([]byte(msg), []byte("SEND 2 128 1 10 99 143")) {
			t.Fatalf("unexpected first SEND packet: %s", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timeout waiting for first bridged packet")
	}

	// An exact retry within the window must be suppressed, not forwarded again.
	router.parseSerialLine(rxLine)

	secondChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			secondChan <- string(buf[:n])
		}
	}()
	select {
	case msg := <-secondChan:
		t.Fatalf("expected duplicate retry to be suppressed, but got another SEND packet: %s", msg)
	case <-time.After(200 * time.Millisecond):
		// expected: nothing else was sent
	}
}

func TestHandleMonitorFrameBuffersWhenNoRoute(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "MONITOR", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	frame := []byte{128, 2, 10, 1, 143, 99}
	frame = append(frame, []byte("monitored")...)
	monitorLine := fmt.Sprintf("MONITOR %s", base64.StdEncoding.EncodeToString(frame))

	router.parseSerialLine(monitorLine)

	pkts := router.windowFor(2).flush(time.Now())
	if len(pkts) != 1 {
		t.Fatalf("expected 1 buffered packet for network 2, got %d", len(pkts))
	}
	if string(pkts[0].data) != "monitored" {
		t.Errorf("expected buffered payload %q, got %q", "monitored", pkts[0].data)
	}
}

func TestHandleBroadcastFrameDoesNotBuffer(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	broadcastBytes := []byte{255, 255, 10, 1, 143, 99, 'h', 'i'}
	broadcastLine := fmt.Sprintf("RX_BROADCAST %s", base64.StdEncoding.EncodeToString(broadcastBytes))

	// Must not panic with zero connections, and must not create a buffering window for the
	// broadcast destination - broadcasts are excluded from buffering entirely.
	router.parseSerialLine(broadcastLine)

	router.mu.RLock()
	_, exists := router.windows[255]
	router.mu.RUnlock()
	if exists {
		t.Errorf("expected no packetWindow to be created for the broadcast destination network")
	}
}

func TestRegisterRemoteNetworksFlushesBufferedPacketsInOrder(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	// Buffer three distinct-key packets (varying port) for network 2 while it has no route.
	for _, port := range []int{10, 20, 30} {
		scoutBytes := []byte{128, 2, 10, 1, 143, byte(port)}
		payload := []byte(fmt.Sprintf("payload-%d", port))
		rxLine := fmt.Sprintf("RX_TRANSMIT %s %s",
			base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString(payload))
		router.parseSerialLine(rxLine)
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	conn := protocol.NewConnection(cliConn, "secret", []int{2}, newMockRouter())
	go conn.RunWriter()

	receivedChan := make(chan string, 3)
	go func() {
		reader := bufio.NewReader(srvConn)
		for i := 0; i < 3; i++ {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			receivedChan <- line
		}
	}()

	router.RegisterRemoteNetworks(conn, []int{2})

	wantOrder := []string{"payload-10", "payload-20", "payload-30"}
	for i, want := range wantOrder {
		select {
		case line := <-receivedChan:
			decodedWant := base64.StdEncoding.EncodeToString([]byte(want))
			if !strings.Contains(line, decodedWant) {
				t.Errorf("flush order mismatch at position %d: expected payload %q in line %q", i, want, line)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timeout waiting for flushed packet %d (%q)", i, want)
		}
	}
}

func TestRegisterRemoteNetworksDropsExpiredBufferedPackets(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 1}
	router := NewRouterEngine(cfg)

	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	rxLine := fmt.Sprintf("RX_TRANSMIT %s %s",
		base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString([]byte("stale")))
	router.parseSerialLine(rxLine)

	time.Sleep(1100 * time.Millisecond)

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	conn := protocol.NewConnection(cliConn, "secret", []int{2}, newMockRouter())
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.RegisterRemoteNetworks(conn, []int{2})

	select {
	case msg := <-receivedChan:
		t.Fatalf("expected expired buffered packet to be dropped, but it was delivered: %s", msg)
	case <-time.After(300 * time.Millisecond):
		// expected: nothing delivered
	}
}

func TestUnregisterRemoteNetworksSurvivesConnectionChurnOnReconnect(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN", RemoteBufferSeconds: 10}
	router := NewRouterEngine(cfg)

	// Register network 2 via connection A, then simulate it dying.
	_, cliConnA := net.Pipe()
	defer cliConnA.Close()
	connA := protocol.NewConnection(cliConnA, "secret", []int{2}, newMockRouter())
	router.RegisterRemoteNetworks(connA, []int{2})
	router.UnregisterRemoteNetworks(connA)

	// Buffer a packet for network 2 while it has no route.
	scoutBytes := []byte{128, 2, 10, 1, 143, 99}
	payloadBytes := []byte("survives reconnect")
	rxLine := fmt.Sprintf("RX_TRANSMIT %s %s",
		base64.StdEncoding.EncodeToString(scoutBytes), base64.StdEncoding.EncodeToString(payloadBytes))
	router.parseSerialLine(rxLine)

	// Reconnect via a brand-new *Connection object B, as client.go's reconnectLoop would.
	srvConnB, cliConnB := net.Pipe()
	defer srvConnB.Close()
	defer cliConnB.Close()
	connB := protocol.NewConnection(cliConnB, "secret", []int{2}, newMockRouter())
	go connB.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConnB.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.RegisterRemoteNetworks(connB, []int{2})

	select {
	case msg := <-receivedChan:
		if !bytes.Contains([]byte(msg), []byte("SEND 2 128 1 10 99 143")) {
			t.Errorf("unexpected flushed packet: %s", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timeout waiting for buffered packet to flush through the new connection")
	}
}

func TestOnRemotePacketPreservesTrueSourceStationAndNetwork(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	// A packet relayed from a remote bridge, originating from network 3, station 20, destined
	// for our local network 1, station 128 (the bridge itself in this example).
	_, cliConn := net.Pipe()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), nil)

	// The bridge must stamp the packet on the physical wire with its true remote origin
	// (network 3, station 20), not the bridge's own configured station/network 0.
	want := "TX 128 1 143 99 aGVsbG8= 20 3\r"
	if got := mockPort.lastWritten(); got != want {
		t.Errorf("unexpected TX command written to board:\n got:  %q\n want: %q", got, want)
	}
}

func TestOnRemotePacketSendsAckAfterSuccessfulDelivery(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	conn.ProtocolVersion = "1.1"
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), nil)

	select {
	case msg := <-receivedChan:
		if strings.TrimSpace(msg) != "ACK 1 128" {
			t.Errorf("expected ACK 1 128 (the delivered station), got %q", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timeout waiting for ACK after successful delivery")
	}
}

func TestOnRemotePacketEchoesSeqOnAckAfterSuccessfulDelivery(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	conn.ProtocolVersion = "1.2"
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	seq := 42
	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), &seq)

	select {
	case msg := <-receivedChan:
		if strings.TrimSpace(msg) != "ACK 1 128 42" {
			t.Errorf("expected ACK 1 128 42 (seq echoed back unchanged), got %q", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timeout waiting for ACK after successful delivery")
	}
}

func TestOnRemotePacketSendsAckWithNoSeqWhenSeqIsNil(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	conn.ProtocolVersion = "1.2"
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), nil)

	select {
	case msg := <-receivedChan:
		if strings.TrimSpace(msg) != "ACK 1 128" {
			t.Errorf("expected ACK 1 128 with no seq field (nil seq in -> nil seq out), got %q", msg)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timeout waiting for ACK after successful delivery")
	}
}

func TestOnRemotePacketDoesNotSendAckWhenNegotiatedVersionIsOnePointZero(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT OK"
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	conn.ProtocolVersion = "1.0"
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), nil)

	select {
	case msg := <-receivedChan:
		t.Errorf("expected no ACK on a connection that negotiated only 1.0, got %q", msg)
	case <-time.After(200 * time.Millisecond):
		// expected: nothing sent
	}
}

func TestOnRemotePacketDoesNotSendAckAfterFailedDelivery(t *testing.T) {
	cfg := &config.Config{LocalNet: 1, BridgeStation: 128, PiconetMode: "LISTEN"}
	router := NewRouterEngine(cfg)

	mockPort := &mockSerialPort{}
	router.serialPort = mockPort
	mockPort.onWrite = func(string) {
		router.txResultChan <- "TX_RESULT NO_DATA_ACK"
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()
	conn := protocol.NewConnection(cliConn, "secret", nil, newMockRouter())
	conn.ProtocolVersion = "1.1"
	go conn.RunWriter()

	receivedChan := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := srvConn.Read(buf)
		if err == nil {
			receivedChan <- string(buf[:n])
		}
	}()

	// OnRemotePacket is synchronous - by the time it returns, all 5 retries (~4.5s of
	// backoff) have already completed, so only a short post-return window is needed to
	// confirm nothing was ever sent.
	router.OnRemotePacket(conn, 1, 128, 3, 20, 99, 143, []byte("hello"), nil)

	select {
	case msg := <-receivedChan:
		t.Errorf("expected no ACK after a failed delivery, got %q", msg)
	case <-time.After(300 * time.Millisecond):
		// expected: nothing sent
	}
}
