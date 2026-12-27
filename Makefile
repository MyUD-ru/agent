VERSION ?= dev
LDFLAGS := -s -w -X github.com/MyUD-ru/agent/internal/buildinfo.Version=$(VERSION)

.PHONY: build test vet fmt clean

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/myud ./cmd/myud

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

clean:
	rm -rf bin
