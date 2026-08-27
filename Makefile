.PHONY: fmt test race vet build run measure docker

fmt:
	gofmt -w $$(find . -name '*.go')

test:
	go test ./... -count=1

race:
	go test -race ./... -count=1

vet:
	go vet ./...

build:
	go build ./...

run:
	go run ./cmd/server

docker:
	docker build -t blueharbor-ops:local .
