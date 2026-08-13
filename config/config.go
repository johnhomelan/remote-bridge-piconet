package config

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type ServerConfig struct {
	Port       int
	Secret     string
	MyNetworks []int
}

type ClientConfig struct {
	Host       string
	Port       int
	Secret     string
	MyNetworks []int
}

type Config struct {
	PiconetDevice string
	PiconetBaud   int
	LocalNet      int
	BridgeStation int
	PiconetMode   string // "LISTEN" or "MONITOR"
	Servers       []ServerConfig
	Clients       []ClientConfig

	// RemoteBufferSeconds is how long (in seconds) a packet destined for a network whose
	// remote bridge connection is currently down is held before being dropped as stale, and
	// how long a recently-forwarded packet is remembered to suppress an exact duplicate
	// retry while the connection is up. 0 disables buffering/dedup.
	RemoteBufferSeconds int
}

func ParseConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	cfg := &Config{
		PiconetDevice:       "",
		PiconetBaud:         115200,
		LocalNet:            1,
		BridgeStation:       128,
		PiconetMode:         "LISTEN",
		RemoteBufferSeconds: 10,
	}

	scanner := bufio.NewScanner(file)
	lineNum := 0

	// Regex patterns
	serverRegex := regexp.MustCompile(`(?i)^server\s+(\d+)\s+(\S+)\s+([\d,]+)`)
	clientRegex := regexp.MustCompile(`(?i)^client\s+([^:\s]+):(\d+)\s+(\S+)\s+([\d,]+)`)

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.ToLower(strings.TrimSpace(parts[0]))
			val := strings.TrimSpace(parts[1])

			switch key {
			case "piconet_device":
				cfg.PiconetDevice = val
			case "piconet_baud":
				baud, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid piconet_baud: %v", lineNum, err)
				}
				cfg.PiconetBaud = baud
			case "local_net":
				net, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid local_net: %v", lineNum, err)
				}
				cfg.LocalNet = net
			case "bridge_station":
				stn, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid bridge_station: %v", lineNum, err)
				}
				if stn < 1 || stn > 254 {
					return nil, fmt.Errorf("line %d: bridge_station must be between 1 and 254", lineNum)
				}
				cfg.BridgeStation = stn
			case "piconet_mode":
				mode := strings.ToUpper(val)
				if mode != "LISTEN" && mode != "MONITOR" {
					return nil, fmt.Errorf("line %d: invalid piconet_mode '%s' (must be LISTEN or MONITOR)", lineNum, val)
				}
				cfg.PiconetMode = mode
			case "remote_buffer_seconds":
				secs, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid remote_buffer_seconds: %v", lineNum, err)
				}
				if secs < 0 {
					return nil, fmt.Errorf("line %d: remote_buffer_seconds must be >= 0", lineNum)
				}
				cfg.RemoteBufferSeconds = secs
			default:
				return nil, fmt.Errorf("line %d: unknown config key %s", lineNum, key)
			}
			continue
		}

		if m := serverRegex.FindStringSubmatch(line); m != nil {
			port, _ := strconv.Atoi(m[1])
			secret := m[2]
			var nets []int
			for _, ns := range strings.Split(m[3], ",") {
				n, _ := strconv.Atoi(ns)
				nets = append(nets, n)
			}
			cfg.Servers = append(cfg.Servers, ServerConfig{Port: port, Secret: secret, MyNetworks: nets})
		} else if m := clientRegex.FindStringSubmatch(line); m != nil {
			host := m[1]
			port, _ := strconv.Atoi(m[2])
			secret := m[3]
			var nets []int
			for _, ns := range strings.Split(m[4], ",") {
				n, _ := strconv.Atoi(ns)
				nets = append(nets, n)
			}
			cfg.Clients = append(cfg.Clients, ClientConfig{Host: host, Port: port, Secret: secret, MyNetworks: nets})
		} else {
			return nil, fmt.Errorf("line %d: syntax error: %s", lineNum, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return cfg, nil
}
