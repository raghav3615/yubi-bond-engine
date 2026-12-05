.PHONY: run test race bench build docker

run:
	go test ./tests/...
	go run ./src/cmd/bondengine -input data/sample_portfolio.json

test:
	go test -v ./tests/...

race:
	go test -race ./tests/...

bench:
	go test -bench=. -benchmem ./tests/...

build:
	go build -trimpath -ldflags="-s -w" -o bin/bondengine ./src/cmd/bondengine

docker:
	docker build -t yubi-bond-engine .
	docker run --rm yubi-bond-engine
