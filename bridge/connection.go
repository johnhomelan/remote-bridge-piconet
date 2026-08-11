package bridge

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"time"
)

type Router interface {
	OnRemotePacket(dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte)
	RegisterRemoteNetworks(conn *Connection, nets []int)
	UnregisterRemoteNetworks(conn *Connection)
}

type Connection struct {
	Conn       net.Conn
	Secret     string
	MyNetworks []int
	Router     Router
	IsClosed   bool
	writerChan chan string
	stopChan   chan struct{}
}

func NewConnection(conn net.Conn, secret string, myNetworks []int, r Router) *Connection {
	return &Connection{
		Conn:       conn,
		Secret:     secret,
		MyNetworks: myNetworks,
		Router:     r,
		writerChan: make(chan string, 100),
		stopChan:   make(chan struct{}),
	}
}

func (c *Connection) Close() {
	if c.IsClosed {
		return
	}
	c.IsClosed = true
	c.Conn.Close()
	close(c.stopChan)
	c.Router.UnregisterRemoteNetworks(c)
}

func (c *Connection) RunWriter() {
	writer := bufio.NewWriter(c.Conn)
	for {
		select {
		case msg := <-c.writerChan:
			_, err := writer.WriteString(msg + "\n")
			if err != nil {
				log.Printf("RemoteBridge: Write error: %v", err)
				c.Close()
				return
			}
			writer.Flush()
		case <-c.stopChan:
			return
		}
	}
}

func (c *Connection) SendPacket(dstNet, dstStn, srcNet, srcStn int, port, flags int, data []byte) {
	if c.IsClosed {
		return
	}
	var msg string
	if len(data) > 0 {
		b64 := base64.StdEncoding.EncodeToString(data)
		msg = fmt.Sprintf("SEND %d %d %d %d %d %d %s", dstNet, dstStn, srcNet, srcStn, port, flags, b64)
	} else {
		msg = fmt.Sprintf("SEND %d %d %d %d %d %d", dstNet, dstStn, srcNet, srcStn, port, flags)
	}
	select {
	case c.writerChan <- msg:
	default:
		log.Printf("RemoteBridge: write buffer full, closing connection")
		c.Close()
	}
}

func (c *Connection) HandleServerHandshake() error {
	reader := bufio.NewReader(c.Conn)
	c.Conn.SetDeadline(time.Now().Add(10 * time.Second))

	// 1. Read HELLO
	line, err := reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read HELLO error: %v", err)
	}
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	if len(parts) < 2 || strings.ToUpper(parts[0]) != "HELLO" {
		return fmt.Errorf("expected HELLO, got: %s", line)
	}

	timestampStr := parts[1]
	ts, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid HELLO timestamp: %s", timestampStr)
	}

	// Validate timestamp (within 60s)
	now := time.Now().Unix()
	diff := now - ts
	if diff < -60 || diff > 60 {
		return fmt.Errorf("timestamp skew too large: skew = %d seconds", diff)
	}

	// Version selection (default to "1.0")
	version := "1.0"
	if len(parts) >= 3 {
		versions := strings.Split(parts[2], ",")
		hasV1 := false
		for _, v := range versions {
			if v == "1.0" {
				hasV1 = true
				break
			}
		}
		if !hasV1 {
			c.Conn.Write([]byte("VERSION_REJECT 1.0\n"))
			return errors.New("no compatible protocol version")
		}
	}

	// 2. Send CHALLENGE
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return fmt.Errorf("generate nonce error: %v", err)
	}
	nonceStr := hex.EncodeToString(nonceBytes)

	challengeMsg := fmt.Sprintf("CHALLENGE %s %s\n", nonceStr, version)
	if _, err := c.Conn.Write([]byte(challengeMsg)); err != nil {
		return fmt.Errorf("write CHALLENGE error: %v", err)
	}

	// 3. Read AUTH
	line, err = reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read AUTH error: %v", err)
	}
	line = strings.TrimSpace(line)
	parts = strings.Fields(line)
	if len(parts) != 2 || strings.ToUpper(parts[0]) != "AUTH" {
		return fmt.Errorf("expected AUTH, got: %s", line)
	}

	clientHmac := parts[1]

	// Compute expected HMAC-SHA256
	mac := hmac.New(sha256.New, []byte(c.Secret))
	mac.Write([]byte(nonceStr + ":" + timestampStr))
	expectedHmac := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(clientHmac), []byte(expectedHmac)) {
		c.Conn.Write([]byte("AUTH_FAIL invalid credentials\n"))
		return errors.New("authentication failed")
	}

	// 4. Send AUTH_OK and NETWORKS
	if _, err := c.Conn.Write([]byte("AUTH_OK\n")); err != nil {
		return fmt.Errorf("write AUTH_OK error: %v", err)
	}

	var netStr []string
	for _, n := range c.MyNetworks {
		netStr = append(netStr, strconv.Itoa(n))
	}
	networksMsg := fmt.Sprintf("NETWORKS %s\n", strings.Join(netStr, ","))
	if _, err := c.Conn.Write([]byte(networksMsg)); err != nil {
		return fmt.Errorf("write NETWORKS error: %v", err)
	}

	// 5. Read peer's NETWORKS
	line, err = reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read client NETWORKS error: %v", err)
	}
	line = strings.TrimSpace(line)
	parts = strings.Fields(line)
	if len(parts) != 2 || strings.ToUpper(parts[0]) != "NETWORKS" {
		return fmt.Errorf("expected NETWORKS from client, got: %s", line)
	}

	var peerNets []int
	for _, ns := range strings.Split(parts[1], ",") {
		n, err := strconv.Atoi(ns)
		if err == nil {
			peerNets = append(peerNets, n)
		}
	}

	c.Router.RegisterRemoteNetworks(c, peerNets)
	c.Conn.SetDeadline(time.Time{}) // clear deadline
	return nil
}

func (c *Connection) HandleClientHandshake() error {
	reader := bufio.NewReader(c.Conn)
	c.Conn.SetDeadline(time.Now().Add(10 * time.Second))

	// 1. Send HELLO
	timestampStr := strconv.FormatInt(time.Now().Unix(), 10)
	helloMsg := fmt.Sprintf("HELLO %s 1.0\n", timestampStr)
	if _, err := c.Conn.Write([]byte(helloMsg)); err != nil {
		return fmt.Errorf("write HELLO error: %v", err)
	}

	// 2. Read CHALLENGE or VERSION_REJECT
	line, err := reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read CHALLENGE error: %v", err)
	}
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return fmt.Errorf("invalid handshake response: %s", line)
	}

	if strings.ToUpper(parts[0]) == "VERSION_REJECT" {
		return fmt.Errorf("server rejected version, supported: %s", parts[1])
	}

	if strings.ToUpper(parts[0]) != "CHALLENGE" {
		return fmt.Errorf("expected CHALLENGE, got: %s", line)
	}

	nonceStr := parts[1]

	// 3. Compute and send AUTH
	mac := hmac.New(sha256.New, []byte(c.Secret))
	mac.Write([]byte(nonceStr + ":" + timestampStr))
	expectedHmac := hex.EncodeToString(mac.Sum(nil))

	authMsg := fmt.Sprintf("AUTH %s\n", expectedHmac)
	if _, err := c.Conn.Write([]byte(authMsg)); err != nil {
		return fmt.Errorf("write AUTH error: %v", err)
	}

	// 4. Read AUTH_OK or AUTH_FAIL
	line, err = reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read AUTH_OK error: %v", err)
	}
	line = strings.TrimSpace(line)
	if strings.HasPrefix(strings.ToUpper(line), "AUTH_FAIL") {
		return fmt.Errorf("server rejected authentication: %s", line)
	}
	if strings.ToUpper(line) != "AUTH_OK" {
		return fmt.Errorf("expected AUTH_OK, got: %s", line)
	}

	// 5. Read server's NETWORKS
	line, err = reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read server NETWORKS error: %v", err)
	}
	line = strings.TrimSpace(line)
	parts = strings.Fields(line)
	if len(parts) != 2 || strings.ToUpper(parts[0]) != "NETWORKS" {
		return fmt.Errorf("expected NETWORKS from server, got: %s", line)
	}

	var peerNets []int
	for _, ns := range strings.Split(parts[1], ",") {
		n, err := strconv.Atoi(ns)
		if err == nil {
			peerNets = append(peerNets, n)
		}
	}

	// 6. Send client's NETWORKS
	var netStr []string
	for _, n := range c.MyNetworks {
		netStr = append(netStr, strconv.Itoa(n))
	}
	networksMsg := fmt.Sprintf("NETWORKS %s\n", strings.Join(netStr, ","))
	if _, err := c.Conn.Write([]byte(networksMsg)); err != nil {
		return fmt.Errorf("write client NETWORKS error: %v", err)
	}

	c.Router.RegisterRemoteNetworks(c, peerNets)
	c.Conn.SetDeadline(time.Time{}) // clear deadline
	return nil
}

func (c *Connection) ReadLoop() {
	defer c.Close()
	reader := bufio.NewReader(c.Conn)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			log.Printf("RemoteBridge: Connection read loop exited: %v", err)
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}

		switch strings.ToUpper(parts[0]) {
		case "SEND":
			if len(parts) < 7 {
				log.Printf("RemoteBridge: Invalid SEND format (too few fields): %s", line)
				continue
			}

			dstNet, err1 := strconv.Atoi(parts[1])
			dstStn, err2 := strconv.Atoi(parts[2])
			srcNet, err3 := strconv.Atoi(parts[3])
			srcStn, err4 := strconv.Atoi(parts[4])
			port, err5 := strconv.Atoi(parts[5])
			flags, err6 := strconv.Atoi(parts[6])

			if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
				log.Printf("RemoteBridge: Invalid numeric fields in SEND: %s", line)
				continue
			}

			var payload []byte
			if len(parts) >= 8 {
				payload, err = base64.StdEncoding.DecodeString(parts[7])
				if err != nil {
					log.Printf("RemoteBridge: Invalid base64 in SEND: %v", err)
					continue
				}
			}

			c.Router.OnRemotePacket(dstNet, dstStn, srcNet, srcStn, port, flags, payload)

		default:
			log.Printf("RemoteBridge: Unknown protocol message: %s", line)
		}
	}
}
