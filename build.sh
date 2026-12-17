#!/bin/sh
# Build glassroom with the Go standard library only: build/glassroom for this machine,
# and build/dist/ for Linux, macOS and Windows on x86-64 and ARM (offer them with serve --dist).
set -eu
cd "$(dirname "$0")"
go vet ./... && go test ./...
export CGO_ENABLED=0
go build -trimpath -ldflags='-s -w' -o build/glassroom .
mkdir -p build/dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
	os=${target%/*} arch=${target#*/} ext=
	[ "$os" = windows ] && ext=.exe
	GOOS=$os GOARCH=$arch go build -trimpath -ldflags='-s -w' -o "build/dist/glassroom-$os-$arch$ext" .
done
cd build && sha256sum glassroom dist/*
