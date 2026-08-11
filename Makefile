# Go Piconet Remote Econet Bridge Makefile

BINARY_NAME=remote-bridge-piconet
BUILD_DIR=build

.PHONY: all build test clean arm32 arm64 mips mipsle mips64 mips64le cross-compile deb rpm openwrt-ipk syno-x86_64 syno-arm64 syno-armv7 syno-i686 syno-all

all: build

build:
	@echo "Building native binary..."
	@mkdir -p $(BUILD_DIR)
	go build -o $(BUILD_DIR)/$(BINARY_NAME)

test:
	@echo "Running all unit tests..."
	go test -v ./...

arm32:
	@echo "Cross-compiling for ARM32 (32-bit Linux / Raspberry Pi)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=arm GOARM=7 go build -o $(BUILD_DIR)/$(BINARY_NAME)-arm32

arm64:
	@echo "Cross-compiling for ARM64 (64-bit Linux / Raspberry Pi)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=arm64 go build -o $(BUILD_DIR)/$(BINARY_NAME)-arm64

mips:
	@echo "Cross-compiling for MIPS (32-bit Big-Endian)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=mips go build -o $(BUILD_DIR)/$(BINARY_NAME)-mips

mipsle:
	@echo "Cross-compiling for MIPSLE (32-bit Little-Endian)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=mipsle go build -o $(BUILD_DIR)/$(BINARY_NAME)-mipsle

mips64:
	@echo "Cross-compiling for MIPS64 (64-bit Big-Endian)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=mips64 go build -o $(BUILD_DIR)/$(BINARY_NAME)-mips64

mips64le:
	@echo "Cross-compiling for MIPS64LE (64-bit Little-Endian)..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=mips64le go build -o $(BUILD_DIR)/$(BINARY_NAME)-mips64le

cross-compile: arm32 arm64 mips mipsle mips64 mips64le
	@echo "Cross-compilation of all targets (ARM and MIPS) complete."

deb: build
	@echo "Creating Debian package (.deb)..."
	@mkdir -p $(BUILD_DIR)/deb/DEBIAN
	@mkdir -p $(BUILD_DIR)/deb/usr/bin
	@mkdir -p $(BUILD_DIR)/deb/etc/remote-bridge-piconet
	@mkdir -p $(BUILD_DIR)/deb/lib/systemd/system
	@cp $(BUILD_DIR)/$(BINARY_NAME) $(BUILD_DIR)/deb/usr/bin/
	@cp bridge.cfg $(BUILD_DIR)/deb/etc/remote-bridge-piconet/
	@cp remote-bridge-piconet.service $(BUILD_DIR)/deb/lib/systemd/system/
	@echo "Package: remote-bridge-piconet" > $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Version: 1.0.0-1" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Section: net" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Priority: optional" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Architecture: amd64" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Maintainer: Econet Devs <econet@piconet.local>" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "Description: Go Piconet Remote Econet Bridge" >> $(BUILD_DIR)/deb/DEBIAN/control
	@echo "  A Remote Econet Bridge that connects a physical Econet network via a Piconet USB-serial device to remote subnets using the TCP-based Remote Bridge Protocol." >> $(BUILD_DIR)/deb/DEBIAN/control
	@dpkg-deb --build $(BUILD_DIR)/deb $(BUILD_DIR)/$(BINARY_NAME)_1.0.0-1_amd64.deb
	@rm -rf $(BUILD_DIR)/deb
	@echo "Debian package created: $(BUILD_DIR)/$(BINARY_NAME)_1.0.0-1_amd64.deb"

rpm: build
	@echo "Creating RPM package (.rpm)..."
	@mkdir -p $(BUILD_DIR)/rpm/BUILD
	@mkdir -p $(BUILD_DIR)/rpm/RPMS
	@mkdir -p $(BUILD_DIR)/rpm/SOURCES
	@mkdir -p $(BUILD_DIR)/rpm/SPECS
	@mkdir -p $(BUILD_DIR)/rpm/SRPMS
	@cp $(BUILD_DIR)/$(BINARY_NAME) $(BUILD_DIR)/rpm/SOURCES/
	@cp bridge.cfg $(BUILD_DIR)/rpm/SOURCES/
	@cp remote-bridge-piconet.service $(BUILD_DIR)/rpm/SOURCES/
	@rpmbuild -bb --define "_topdir $(PWD)/$(BUILD_DIR)/rpm" --define "_sourcedir $(PWD)/$(BUILD_DIR)/rpm/SOURCES" remote-bridge-piconet.spec
	@cp $(BUILD_DIR)/rpm/RPMS/*/*.rpm $(BUILD_DIR)/
	@rm -rf $(BUILD_DIR)/rpm
	@echo "RPM package created in $(BUILD_DIR)/"

openwrt-ipk: mips
	@echo "Creating OpenWrt package (.ipk) for MIPS..."
	@mkdir -p $(BUILD_DIR)/ipk/control
	@mkdir -p $(BUILD_DIR)/ipk/data/usr/bin
	@mkdir -p $(BUILD_DIR)/ipk/data/etc/remote-bridge-piconet
	@mkdir -p $(BUILD_DIR)/ipk/data/etc/init.d
	@cp $(BUILD_DIR)/$(BINARY_NAME)-mips $(BUILD_DIR)/ipk/data/usr/bin/remote-bridge-piconet
	@cp bridge.cfg $(BUILD_DIR)/ipk/data/etc/remote-bridge-piconet/
	@cp remote-bridge-piconet.init $(BUILD_DIR)/ipk/data/etc/init.d/remote-bridge-piconet
	@chmod +x $(BUILD_DIR)/ipk/data/etc/init.d/remote-bridge-piconet
	@echo "Package: remote-bridge-piconet" > $(BUILD_DIR)/ipk/control/control
	@echo "Version: 1.0.0-1" >> $(BUILD_DIR)/ipk/control/control
	@echo "Section: net" >> $(BUILD_DIR)/ipk/control/control
	@echo "Architecture: mips" >> $(BUILD_DIR)/ipk/control/control
	@echo "Maintainer: Econet Devs <econet@piconet.local>" >> $(BUILD_DIR)/ipk/control/control
	@echo "Description: Go Piconet Remote Econet Bridge" >> $(BUILD_DIR)/ipk/control/control
	@cd $(BUILD_DIR)/ipk/control && tar -czf ../control.tar.gz .
	@cd $(BUILD_DIR)/ipk/data && tar -czf ../data.tar.gz .
	@echo "2.0" > $(BUILD_DIR)/ipk/debian-binary
	@cd $(BUILD_DIR)/ipk && tar -czf ../$(BINARY_NAME)_1.0.0-1_mips.ipk debian-binary control.tar.gz data.tar.gz
	@rm -rf $(BUILD_DIR)/ipk
	@echo "OpenWrt package created: $(BUILD_DIR)/$(BINARY_NAME)_1.0.0-1_mips.ipk"

# Synology Package (SPK) architectures
# Synology CPUs:
# - x86_64: GOOS=linux GOARCH=amd64 (Intel/AMD modern NAS)
# - arm64: GOOS=linux GOARCH=arm64 (newer ARM64 NAS like rtd1296)
# - armv7: GOOS=linux GOARCH=arm GOARM=7 (armv7hf NAS and routers/APs like RT2600ac)
# - i686: GOOS=linux GOARCH=386 (older 32-bit x86 NAS)

syno-x86_64: build
	@synology/build-spk.sh "x86_64" $(BUILD_DIR)/$(BINARY_NAME) $(BUILD_DIR)

syno-arm64: arm64
	@synology/build-spk.sh "arm64" $(BUILD_DIR)/$(BINARY_NAME)-arm64 $(BUILD_DIR)

syno-armv7: arm32
	@synology/build-spk.sh "armv7" $(BUILD_DIR)/$(BINARY_NAME)-arm32 $(BUILD_DIR)

syno-i686:
	@echo "Cross-compiling for i686..."
	@mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=386 go build -o $(BUILD_DIR)/$(BINARY_NAME)-i686
	@synology/build-spk.sh "i686" $(BUILD_DIR)/$(BINARY_NAME)-i686 $(BUILD_DIR)

syno-all: syno-x86_64 syno-arm64 syno-armv7 syno-i686
	@echo "Synology SPK package compilation complete for all architectures."

clean:
	@echo "Cleaning up build directory..."
	rm -rf $(BUILD_DIR)
