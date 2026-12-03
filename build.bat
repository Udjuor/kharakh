@echo off
go run ./tools/mkres
set GOOS=windows
set GOARCH=amd64
go build -trimpath -ldflags "-H windowsgui -s -w" -o Kharakh-Setup.exe .
