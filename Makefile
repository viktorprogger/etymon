.PHONY: build test lint clean install coverage help

help:
	@echo "Available targets:"
	@echo "  build      - Build the php-lsp binary"
	@echo "  test       - Run all tests"
	@echo "  lint       - Run golangci-lint"
	@echo "  clean      - Remove build artifacts"
	@echo "  install    - Install php-lsp to GOPATH/bin"
	@echo "  coverage   - Generate test coverage report"

build:
	@echo "Building php-lsp..."
	@go build -o bin/php-lsp ./cmd/php-lsp

test:
	@echo "Running tests..."
	@go test -v -race ./...

lint:
	@echo "Running linters..."
	@golangci-lint run

clean:
	@echo "Cleaning build artifacts..."
	@rm -rf bin/ coverage.txt coverage.html

install:
	@echo "Installing php-lsp..."
	@go install ./cmd/php-lsp

coverage:
	@echo "Generating coverage report..."
	@go test -coverprofile=coverage.txt ./...
	@go tool cover -html=coverage.txt -o coverage.html
	@echo "Coverage report generated: coverage.html"
