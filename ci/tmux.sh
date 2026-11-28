#!/bin/sh
# Installs what the tests drive: OpenSSH, the system's tmux, and one tmux release built from its tarball into a
# prefix.
# Usage: ci/tmux.sh VERSION PREFIX
set -eu
version=$1
prefix=$2
sudo apt-get update -q
sudo apt-get install -y -q tmux openssh-server openssh-client libevent-dev libncurses-dev bison pkg-config build-essential
if [ -x "$prefix/bin/tmux" ]; then
	"$prefix/bin/tmux" -V
	exit 0
fi
work=$(mktemp -d)
curl -fsSL -o "$work/tmux.tar.gz" "https://github.com/tmux/tmux/releases/download/$version/tmux-$version.tar.gz"
mkdir "$work/src"
tar -xzf "$work/tmux.tar.gz" -C "$work/src" --strip-components=1
cd "$work/src"
./configure -q --prefix="$prefix"
make -s -j"$(nproc)"
make -s install
"$prefix/bin/tmux" -V
