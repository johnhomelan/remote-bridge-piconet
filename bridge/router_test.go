package bridge

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net"
	"remote-bridge-piconet/config"
	"testing"
	"time"
)

type dummyConn struct {
	net.Conn
}

func (d *dummyConn) Close() error {
	return nil
}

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
	conn := NewConnection(cliConn, "secret", []int{2}, mockRouter)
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
