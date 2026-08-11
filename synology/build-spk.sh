#!/bin/bash
set -e

ARCH=$1
BIN_PATH=$2
OUT_DIR=$3
SPK_NAME="remote-bridge-piconet"
VERSION="1.0.0-1"

if [ -z "$ARCH" ] || [ -z "$BIN_PATH" ] || [ -z "$OUT_DIR" ]; then
	echo "Usage: $0 <arch> <bin_path> <out_dir>"
	exit 1
fi

# Ensure absolute output directory path
mkdir -p "$OUT_DIR"
OUT_DIR_ABS=$(cd "$OUT_DIR" && pwd)

# Setup temp staging area
rm -rf build/syno_tmp
mkdir -p build/syno_tmp/target/bin
mkdir -p build/syno_tmp/target/etc
mkdir -p build/syno_tmp/scripts
mkdir -p build/syno_tmp/conf

# Copy binary & config into target directory
cp "$BIN_PATH" build/syno_tmp/target/bin/remote-bridge-piconet
cp bridge.cfg build/syno_tmp/target/etc/

# Tar package.tgz
cd build/syno_tmp/target
tar -czf ../package.tgz .
cd - > /dev/null

# Copy scripts & conf
cp synology/start-stop-status build/syno_tmp/scripts/
chmod +x build/syno_tmp/scripts/start-stop-status
cp synology/conf/privilege build/syno_tmp/conf/

# Write INFO file
cat <<EOF > build/syno_tmp/INFO
package="remote-bridge-piconet"
version="$VERSION"
arch="$ARCH"
maintainer="Econet Devs"
distributor="Econet Devs"
description="Go Piconet Remote Econet Bridge"
displayname="Piconet Econet Bridge"
support_center="https://github.com/jprayner/piconet"
silent_install="yes"
silent_uninstall="yes"
silent_upgrade="yes"
firmware="6.0-7321"
EOF

# Tar the SPK
cd build/syno_tmp
tar -cf "${OUT_DIR_ABS}/${SPK_NAME}_${VERSION}_${ARCH}.spk" INFO package.tgz scripts conf
cd - > /dev/null

rm -rf build/syno_tmp
echo "Built Synology SPK for $ARCH: ${OUT_DIR_ABS}/${SPK_NAME}_${VERSION}_${ARCH}.spk"
