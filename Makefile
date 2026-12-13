.PHONY: build test lint vet tidy clean

BIN := bin/codetective

build:
	go build -o $(BIN) ./cmd/codetective
	cp -r rules bin/rules 2>/dev/null || true

test:
	go test ./...

vet:
	go vet ./...

lint: vet
	@command -v staticcheck >/dev/null 2>&1 && staticcheck ./... || echo "staticcheck not installed (go install honnef.co/go/tools/cmd/staticcheck@latest)"

tidy:
	go mod tidy

clean:
	rm -rf bin/ dist/
