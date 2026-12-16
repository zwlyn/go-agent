#!/usr/bin/env sh
set -eu
cd "$(dirname "$0")"
go test ./...
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -H windowsgui' -o dist/OpenCode-Studio-Go-0.14.2-dev.exe .
