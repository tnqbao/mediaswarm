.PHONY: test vet build tidy

tidy:
	go mod tidy

vet:
	go vet ./...

test:
	go test -race ./...

build:
	go build -o bin/mediaswarm ./cmd/mediaswarm
