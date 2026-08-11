package bridge

import (
	"bytes"
	"net"
	"sync"
	"testing"
	"time"
)

type mockRouter struct {
	mu            sync.Mutex
	registered    map[*Connection][]int
	packets       []packetInfo
	unregistered  []*Connection
}

type packetInfo struct {
	dstNet, dstStn int
	srcNet, srcStn int
	port, flags    int
	data           []byte
}

func newMockRouter() *mockRouter {
	return &mockRouter{
		registered: make(map[*Connection][]int),
	}
}

func (m *mockRouter) OnRemotePacket(dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.packets = append(m.packets, packetInfo{
		dstNet: dstNet, dstStn: dstStn,
		srcNet: srcNet, srcStn: srcStn,
		port: port, flags: flags,
		data: data,
	})
}

func (m *mockRouter) RegisterRemoteNetworks(conn *Connection, nets []int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.registered[conn] = nets
}

func (m *mockRouter) UnregisterRemoteNetworks(conn *Connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unregistered = append(m.unregistered, conn)
}

func TestConnectionHandshakeAndData(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	secret := "secret-auth-key"
	serverNets := []int{1, 2}
	clientNets := []int{10, 20}

	srvRouter := newMockRouter()
	cliRouter := newMockRouter()

	srvBridgeConn := NewConnection(serverConn, secret, serverNets, srvRouter)
	cliBridgeConn := NewConnection(clientConn, secret, clientNets, cliRouter)

	errChan := make(chan error, 2)

	// Run server handshake in background
	go func() {
		err := srvBridgeConn.HandleServerHandshake()
		errChan <- err
	}()

	// Run client handshake
	err := cliBridgeConn.HandleClientHandshake()
	if err != nil {
		t.Fatalf("client handshake failed: %v", err)
	}

	// Wait for server handshake to finish
	err = <-errChan
	if err != nil {
		t.Fatalf("server handshake failed: %v", err)
	}

	// Verify networks registered
	srvRouter.mu.Lock()
	cliNetsRegistered := srvRouter.registered[srvBridgeConn]
	srvRouter.mu.Unlock()

	if len(cliNetsRegistered) != 2 || cliNetsRegistered[0] != 10 || cliNetsRegistered[1] != 20 {
		t.Errorf("server didn't register client networks correctly: %+v", cliNetsRegistered)
	}

	cliRouter.mu.Lock()
	srvNetsRegistered := cliRouter.registered[cliBridgeConn]
	cliRouter.mu.Unlock()

	if len(srvNetsRegistered) != 2 || srvNetsRegistered[0] != 1 || srvNetsRegistered[1] != 2 {
		t.Errorf("client didn't register server networks correctly: %+v", srvNetsRegistered)
	}

	// Start reading and writing loops
	go srvBridgeConn.RunWriter()
	go srvBridgeConn.ReadLoop()

	go cliBridgeConn.RunWriter()
	go cliBridgeConn.ReadLoop()

	// Test SEND packet from client to server
	cliBridgeConn.SendPacket(1, 254, 10, 5, 151, 128, []byte("PacketData"))

	// Give reader some time to receive the packet
	time.Sleep(100 * time.Millisecond)

	srvRouter.mu.Lock()
	packetCount := len(srvRouter.packets)
	var pkt packetInfo
	if packetCount == 1 {
		pkt = srvRouter.packets[0]
	}
	srvRouter.mu.Unlock()

	if packetCount != 1 {
		t.Fatalf("expected 1 packet received at server, got: %d", packetCount)
	}

	if pkt.dstNet != 1 || pkt.dstStn != 254 || pkt.srcNet != 10 || pkt.srcStn != 5 || pkt.port != 151 || pkt.flags != 128 {
		t.Errorf("received unexpected packet header: %+v", pkt)
	}
	if !bytes.Equal(pkt.data, []byte("PacketData")) {
		t.Errorf("expected payload %q, got: %q", "PacketData", pkt.data)
	}

	srvBridgeConn.Close()
	cliBridgeConn.Close()
}
