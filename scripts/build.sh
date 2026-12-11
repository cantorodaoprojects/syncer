#!/bin/sh
# Compila los dos ejecutables en la carpeta bin/
set -e
cd "$(dirname "$0")/.."
mkdir -p bin
go build -o bin/syncer ./cmd/syncer
go build -o bin/syncerd ./cmd/syncerd
echo "Listo: bin/syncer y bin/syncerd"
