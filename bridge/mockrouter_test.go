package bridge

import (
	"sync"

	protocol "github.com/johnhomelan/remote-bridge-protocol/bridge"
)

// mockRouter is a protocol.Router test double used by router_test.go to
// exercise RouterEngine's own dispatch logic in isolation from a real
// Remote Bridge Protocol connection.
type mockRouter struct {
	mu           sync.Mutex
	registered   map[*protocol.Connection][]int
	packets      []packetInfo
	unregistered []*protocol.Connection
}

type packetInfo struct {
	dstNet, dstStn int
	srcNet, srcStn int
	port, flags    int
	data           []byte
	seq            *int
}

func newMockRouter() *mockRouter {
	return &mockRouter{
		registered: make(map[*protocol.Connection][]int),
	}
}

func (m *mockRouter) OnRemotePacket(conn *protocol.Connection, dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte, seq *int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.packets = append(m.packets, packetInfo{
		dstNet: dstNet, dstStn: dstStn,
		srcNet: srcNet, srcStn: srcStn,
		port: port, flags: flags,
		data: data,
		seq:  seq,
	})
}

func (m *mockRouter) OnRemoteAck(net, stn int, seq *int) {}

func (m *mockRouter) RegisterRemoteNetworks(conn *protocol.Connection, nets []int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.registered[conn] = nets
}

func (m *mockRouter) UnregisterRemoteNetworks(conn *protocol.Connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unregistered = append(m.unregistered, conn)
}
