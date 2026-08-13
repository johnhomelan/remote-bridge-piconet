package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	protocol "github.com/johnhomelan/remote-bridge-protocol/bridge"

	"remote-bridge-piconet/bridge"
	"remote-bridge-piconet/config"
)

func main() {
	configPath := flag.String("config", "bridge.cfg", "Path to the configuration file")
	flag.Parse()

	log.Println("Piconet Remote Econet Bridge starting...")

	// 1. Load and parse configuration
	cfg, err := config.ParseConfig(*configPath)
	if err != nil {
		log.Fatalf("Failed to parse configuration file %s: %v", *configPath, err)
	}
	log.Printf("Configuration loaded successfully from %s", *configPath)
	log.Printf("Piconet Device: %s, Local Net: %d, Bridge Station: %d, Mode: %s",
		cfg.PiconetDevice, cfg.LocalNet, cfg.BridgeStation, cfg.PiconetMode)

	// 2. Create the Router Engine
	router := bridge.NewRouterEngine(cfg)

	// 3. Instantiate and start Remote Bridge TCP Servers
	var servers []*protocol.Server
	for _, sc := range cfg.Servers {
		srv := protocol.NewServer(sc.Port, sc.Secret, sc.MyNetworks, router)
		if err := srv.Start(); err != nil {
			log.Fatalf("Failed to start RemoteBridge server on port %d: %v", sc.Port, err)
		}
		servers = append(servers, srv)
	}

	// 4. Instantiate and start Remote Bridge TCP Clients
	var clients []*protocol.Client
	for _, cc := range cfg.Clients {
		cli := protocol.NewClient(cc.Host, cc.Port, cc.Secret, cc.MyNetworks, router)
		cli.Start()
		clients = append(clients, cli)
	}

	// 5. Start Piconet Serial Port routing
	if err := router.Start(); err != nil {
		log.Fatalf("Failed to start router engine: %v", err)
	}

	log.Println("Piconet Remote Econet Bridge is fully running. Press Ctrl+C to terminate.")

	// 6. Graceful shutdown handler
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	log.Println("Shutting down Piconet Remote Econet Bridge gracefully...")

	// Stop local serial routing first
	router.Stop()

	// Stop servers
	for _, srv := range servers {
		srv.Stop()
	}

	// Stop clients
	for _, cli := range clients {
		cli.Stop()
	}

	log.Println("Piconet Remote Econet Bridge stopped.")
}
