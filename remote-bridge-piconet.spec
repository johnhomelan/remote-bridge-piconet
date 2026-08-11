Name:           remote-bridge-piconet
Version:        1.0.0
Release:        1%{?dist}
Summary:        Go Piconet Remote Econet Bridge
License:        MIT
URL:            https://github.com/jprayner/piconet

%description
A Remote Econet Bridge that connects a physical Econet network via a Piconet USB-serial device to remote subnets using the TCP-based Remote Bridge Protocol.

%prep
# No prep needed

%build
# Build is done via make externally

%install
mkdir -p %{buildroot}/usr/bin
mkdir -p %{buildroot}/etc/remote-bridge-piconet
mkdir -p %{buildroot}/usr/lib/systemd/system
cp %{_sourcedir}/remote-bridge-piconet %{buildroot}/usr/bin/
cp %{_sourcedir}/bridge.cfg %{buildroot}/etc/remote-bridge-piconet/
cp %{_sourcedir}/remote-bridge-piconet.service %{buildroot}/usr/lib/systemd/system/

%files
/usr/bin/remote-bridge-piconet
%config(noreplace) /etc/remote-bridge-piconet/bridge.cfg
/usr/lib/systemd/system/remote-bridge-piconet.service
