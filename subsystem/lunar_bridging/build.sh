#!/bin/sh
set -eu

rm -rf dist
mkdir -p dist
cp server.js run.sh package.json README.md dist/
chmod 755 dist/run.sh
