#!/bin/sh
# Сборка на любой ОС с Go 1.22+:  sh build.sh
go run ./tools/mkres
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o Kharakh-Setup.exe .
