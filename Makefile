.PHONY: build test vet dashboards docker-build clean

BINARY := bin/mimate
VERSION ?= v1.0.0-rc.5
LDFLAGS := -s -w -X main.Version=$(VERSION)

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/mimate

test:
	go test -race -v ./...

vet:
	go vet ./...

dashboards:
	go run ./cmd/gen-dashboards

docker-build:
	docker build -t mimate:$(VERSION) .

clean:
	rm -rf bin/ coverage.txt
