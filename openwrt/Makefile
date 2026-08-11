include $(TOPDIR)/rules.mk

PKG_NAME:=remote-bridge-piconet
PKG_VERSION:=1.0.0
PKG_RELEASE:=1

PKG_MAINTAINER:=Econet Devs <econet@piconet.local>
PKG_LICENSE:=MIT

include $(INCLUDE_DIR)/package.mk
include $(INCLUDE_DIR)/golang.mk

define Package/remote-bridge-piconet
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Go Piconet Remote Econet Bridge
  DEPENDS:=$(GO_ARCH_DEPENDS)
endef

define Package/remote-bridge-piconet/description
  A Remote Econet Bridge that connects a physical Econet network via a Piconet USB-serial device to remote subnets using the TCP-based Remote Bridge Protocol.
endef

GO_PKG_BUILD_VARS += GO111MODULE=on

define Package/remote-bridge-piconet/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) $(GO_PKG_BUILD_BIN_DIR)/remote-bridge-piconet $(1)/usr/bin/
	$(INSTALL_DIR) $(1)/etc/remote-bridge-piconet
	$(INSTALL_CONF) ./files/bridge.cfg $(1)/etc/remote-bridge-piconet/
	$(INSTALL_DIR) $(1)/etc/init.d
	$(INSTALL_BIN) ./files/remote-bridge-piconet.init $(1)/etc/init.d/remote-bridge-piconet
endef

$(eval $(call BuildPackage,remote-bridge-piconet))
