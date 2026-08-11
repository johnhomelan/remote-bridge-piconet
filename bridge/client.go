package bridge

import (
	"fmt"
	"log"
	"net"
	"time"
)

type Client struct {
	Host       string
	Port       int
	Secret     string
	MyNetworks []int
	Router     Router
	stopChan   chan struct{}
}

func NewClient(host string, port int, secret string, myNetworks []int, r Router) *Client {
	return &Client{
		Host:       host,
		Port:       port,
		Secret:     secret,
		MyNetworks: myNetworks,
		Router:     r,
		stopChan:   make(chan struct{}),
	}
}

func (c *Client) Start() {
	go c.reconnectLoop()
}

func (c *Client) Stop() {
	close(c.stopChan)
}

func (c *Client) reconnectLoop() {
	backoff := 5 * time.Second
	maxBackoff := 300 * time.Second

	for {
		addr := fmt.Sprintf("%s:%d", c.Host, c.Port)
		log.Printf("RemoteBridge: Connecting to server at %s", addr)

		conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
		if err != nil {
			log.Printf("RemoteBridge: Connection to %s failed: %v. Retrying in %v...", addr, err, backoff)
			select {
			case <-c.stopChan:
				return
			case <-time.After(backoff):
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
		}

		// Reset backoff on successful TCP connection
		backoff = 5 * time.Second

		log.Printf("RemoteBridge: Connected to %s, starting handshake...", addr)
		connection := NewConnection(conn, c.Secret, c.MyNetworks, c.Router)

		if err := connection.HandleClientHandshake(); err != nil {
			log.Printf("RemoteBridge: Handshake failed with %s: %v", addr, err)
			connection.Close()
			select {
			case <-c.stopChan:
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}

		log.Printf("RemoteBridge: Handshake successful with %s", addr)
		go connection.RunWriter()

		// ReadLoop blocks until connection is closed
		connection.ReadLoop()

		log.Printf("RemoteBridge: Connection to %s closed. Reconnecting...", addr)

		select {
		case <-c.stopChan:
			return
		default:
			// wait a brief moment before reconnecting
			time.Sleep(2 * time.Second)
		}
	}
}
