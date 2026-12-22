VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  = -s -w -X main.version=$(VERSION)
TARGETS  = linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: build test check dist clean

build: ## build ./rahyab for this machine
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o rahyab .

test:
	go test ./...

check: test ## everything CI checks
	test -z "$$(gofmt -l .)"
	go vet ./...
	sh -n install.sh

dist: ## build every release binary and checksums.txt into dist/
	mkdir -p dist
	@set -e; for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; \
		[ "$$os" != windows ] || ext=.exe; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch GOARM=6 go build -trimpath \
			-ldflags "$(LDFLAGS)" -o "dist/rahyab-$$os-$$arch$$ext" .; \
	done
	cd dist && sha256sum rahyab-* > checksums.txt

clean:
	rm -rf rahyab dist
