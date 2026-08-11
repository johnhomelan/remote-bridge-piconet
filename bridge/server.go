package bridge

import (
	"fmt"
	"log"
	"net"
)

type Server struct {
	Port       int
	Secret     string
	MyNetworks []int
	Router     Router
	listener   net.Listener
	stopChan   chan struct{}
}

func NewServer(port int, secret string, myNetworks []int, r Router) *Server {
	return &Server{
		Port:       port,
		Secret:     secret,
		MyNetworks: myNetworks,
		Router:     r,
		stopChan:   make(chan struct{}),
	}
}

func (s *Server) Start() error {
	addr := fmt.Sprintf(":%d", s.Port)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.listener = l
	log.Printf("RemoteBridge: TCP Server listening on %s", addr)

	go func() {
		for {
			conn, err := s.listener.Accept()
			if err != nil {
				select {
				case <-s.stopChan:
					return
				default:
					log.Printf("RemoteBridge: Accept error: %v", err)
					continue
				}
			}

			go s.handleConnection(conn)
		}
	}()

	return nil
}

func (s *Server) Stop() {
	close(s.stopChan)
	if s.listener != nil {
		s.listener.Close()
	}
}

func (s *Server) handleConnection(conn net.Conn) {
	log.Printf("RemoteBridge: Accepted incoming TCP connection from %s", conn.RemoteAddr())
	c := NewConnection(conn, s.Secret, s.MyNetworks, s.Router)

	if err := c.HandleServerHandshake(); err != nil {
		log.Printf("RemoteBridge: Handshake failed with %s: %v", conn.RemoteAddr(), err)
		c.Close()
		return
	}

	log.Printf("RemoteBridge: Handshake successful with %s", conn.RemoteAddr())
	go c.RunWriter()
	c.ReadLoop()
}
