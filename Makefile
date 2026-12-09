GO ?= go

.PHONY: build test lint vendor docker testdata

build:
	CGO_ENABLED=0 $(GO) build -trimpath -o mdpub .

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...
	staticcheck ./...
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)

# Re-download Mermaid / KaTeX into web/static/vendor (versions in the script).
vendor:
	./scripts/vendor.sh

# Regenerate the EXIF test images.
testdata:
	$(GO) run ./internal/imageproc/testdata/gen.go

docker:
	docker build -t mdpub:latest .
