.PHONY: build tunnel-agents web test browser-test install desktop-linux desktop-windows server-linux

build: web tunnel-agents
	CGO_ENABLED=0 go build -trimpath -o bin/ssh-gateway ./cmd/ssh-gateway

tunnel-agents:
	mkdir -p bin/agents
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/agents/ssh-gateway-tunnel-linux-amd64 ./cmd/ssh-gateway-tunnel
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o bin/agents/ssh-gateway-tunnel-linux-arm64 ./cmd/ssh-gateway-tunnel
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/agents/ssh-gateway-tunnel-windows-amd64.exe ./cmd/ssh-gateway-tunnel

web:
	cd web && npm ci && npm run build

test:
	go test -race ./... -timeout=120s
	go vet ./...

browser-test: web
	cd web && npm test

install: build
	./scripts/install.sh

desktop-linux: web
	go -C desktop build -tags 'desktop,production,webkit2_41' -o ../dist/ssh-gateway-desktop .
	bash packaging/linux/build.sh

desktop-windows: web
	go -C desktop run ./tools/winres
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go -C desktop build -tags 'desktop,production' -ldflags '-H windowsgui' -o ../dist/ssh-gateway-desktop-windows.exe .

server-linux: web
	bash packaging/server/build.sh
