#!/bin/sh
set -eu

export PORT="${PORT:-8000}"
exec node server.js
