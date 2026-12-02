.PHONY: web-embed build build-no-ui test

web-embed:
	cd web && bun install --frozen-lockfile && bun run build:embed
	touch internal/webui/dist/.gitkeep

build: web-embed
	CGO_ENABLED=0 go build -o convened ./cmd/convened
	CGO_ENABLED=0 go build -o convene ./cmd/convene

build-no-ui:
	CGO_ENABLED=0 go build -o convened ./cmd/convened
	CGO_ENABLED=0 go build -o convene ./cmd/convene

test:
	CGO_ENABLED=0 go test -count=1 ./...
	cd web && bunx tsc --noEmit
