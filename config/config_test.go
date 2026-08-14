package config

import (
	"os"
	"testing"
)

func TestParseConfig(t *testing.T) {
	content := `
# Sample bridge configuration
piconet_device = /dev/ttyACM0
piconet_baud = 115200
local_net = 1
bridge_station = 128
piconet_mode = LISTEN
remote_buffer_seconds = 30

client 192.168.1.50:9999 secret456 3,4
`
	tmpfile, err := os.CreateTemp("", "bridge_test*.cfg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	tmpfile.Close()

	cfg, err := ParseConfig(tmpfile.Name())
	if err != nil {
		t.Fatalf("Failed to parse config: %v", err)
	}

	if cfg.PiconetDevice != "/dev/ttyACM0" {
		t.Errorf("Expected piconet_device /dev/ttyACM0, got %s", cfg.PiconetDevice)
	}
	if cfg.PiconetBaud != 115200 {
		t.Errorf("Expected piconet_baud 115200, got %d", cfg.PiconetBaud)
	}
	if cfg.LocalNet != 1 {
		t.Errorf("Expected local_net 1, got %d", cfg.LocalNet)
	}
	if cfg.BridgeStation != 128 {
		t.Errorf("Expected bridge_station 128, got %d", cfg.BridgeStation)
	}
	if cfg.PiconetMode != "LISTEN" {
		t.Errorf("Expected piconet_mode LISTEN, got %s", cfg.PiconetMode)
	}
	if cfg.RemoteBufferSeconds != 30 {
		t.Errorf("Expected remote_buffer_seconds 30, got %d", cfg.RemoteBufferSeconds)
	}

	if len(cfg.Clients) != 1 {
		t.Errorf("Expected 1 client, got %d", len(cfg.Clients))
	} else {
		c := cfg.Clients[0]
		if c.Host != "192.168.1.50" || c.Port != 9999 || c.Secret != "secret456" || len(c.MyNetworks) != 2 || c.MyNetworks[0] != 3 || c.MyNetworks[1] != 4 {
			t.Errorf("Unexpected client config: %+v", c)
		}
	}
}

func TestParseConfigRemoteBufferSecondsDefault(t *testing.T) {
	content := `
piconet_device = /dev/ttyACM0
local_net = 1
bridge_station = 128
piconet_mode = LISTEN
`
	tmpfile, err := os.CreateTemp("", "bridge_test*.cfg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	tmpfile.Close()

	cfg, err := ParseConfig(tmpfile.Name())
	if err != nil {
		t.Fatalf("Failed to parse config: %v", err)
	}

	if cfg.RemoteBufferSeconds != 10 {
		t.Errorf("Expected default remote_buffer_seconds 10, got %d", cfg.RemoteBufferSeconds)
	}
}

func TestParseConfigInvalidRemoteBufferSeconds(t *testing.T) {
	cases := []string{
		"remote_buffer_seconds = notanumber",
		"remote_buffer_seconds = -5",
	}

	for _, badLine := range cases {
		content := "local_net = 1\nbridge_station = 128\npiconet_mode = LISTEN\n" + badLine + "\n"

		tmpfile, err := os.CreateTemp("", "bridge_test*.cfg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tmpfile.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		tmpfile.Close()

		_, err = ParseConfig(tmpfile.Name())
		os.Remove(tmpfile.Name())
		if err == nil {
			t.Errorf("expected error parsing config with %q, got nil", badLine)
		}
	}
}

func TestParseConfigRejectsServerDirective(t *testing.T) {
	content := "local_net = 1\nbridge_station = 128\npiconet_mode = LISTEN\nserver 9999 secret123 1\n"

	tmpfile, err := os.CreateTemp("", "bridge_test*.cfg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	tmpfile.Close()

	if _, err := ParseConfig(tmpfile.Name()); err == nil {
		t.Fatal("expected ParseConfig to reject a 'server' directive, got nil error")
	}
}
