#!/bin/bash
set -e

source "buildScript/init/env.sh"
ENV_NB4A=1
source "buildScript/lib/core/get_source_env.sh"
pushd ..

####

if [ ! -d "sing-box" ]; then
  git clone --no-checkout https://github.com/MatsuriDayo/sing-box.git
fi
pushd sing-box
git checkout "$COMMIT_SING_BOX"
popd

####

if [ ! -d "libneko" ]; then
  git clone --no-checkout https://github.com/MatsuriDayo/libneko.git
fi
pushd libneko
git checkout "$COMMIT_LIBNEKO"
popd

####

if [ ! -d "tsubasa" ]; then
  git clone --depth 1 --branch v1.312.25 https://github.com/AFK-in-RL/tsubasa.git
fi
sed -i 's/^go 1\.27\.[0-9]*/go 1.25.0/' tsubasa/go.mod
sed -i 's|golang.org/x/crypto v[0-9.]*|golang.org/x/crypto v0.41.0|' tsubasa/go.mod
sed -i 's|golang.org/x/net v[0-9.]*|golang.org/x/net v0.43.0|' tsubasa/go.mod
sed -i 's|golang.org/x/sys v[0-9.]*|golang.org/x/sys v0.35.0|' tsubasa/go.mod
sed -i 's|golang.org/x/time v[0-9.]*|golang.org/x/time v0.10.0|' tsubasa/go.mod

####

popd
