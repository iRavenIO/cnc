# One self-contained binary per platform: rclone is inside, no cgo.
PLATFORMS = darwin-arm64 darwin-amd64 linux-arm64 linux-amd64
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: build test vet dist clean

build:
	go build -o cnc .

test:
	go test -count=1 -race ./...

vet:
	@for os in linux darwin; do echo "vet $$os"; GOOS=$$os go vet ./... || exit 1; done

dist:
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%-*}; arch=$${p#*-}; \
		echo "dist/cnc-$$p"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/cnc-$$p . || exit 1; \
	done
	@ls -l dist

clean:
	rm -rf dist cnc
