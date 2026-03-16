.PHONY: build test lint clean install coverage help fmt vet staticcheck docker docker-build docker-run ci-test ci-lint release-snapshot release-check

help:
	@echo "Available targets:"
	@echo "  build           - Build the php-etymon binary"
	@echo "  test            - Run all tests"
	@echo "  lint            - Run golangci-lint"
	@echo "  fmt             - Format code with gofmt"
	@echo "  vet             - Run go vet"
	@echo "  staticcheck     - Run staticcheck"
	@echo "  clean           - Remove build artifacts"
	@echo "  install         - Install php-etymon to GOPATH/bin"
	@echo "  coverage        - Generate test coverage report"
	@echo "  docker-build    - Build Docker image"
	@echo "  docker-run      - Run Docker container"
	@echo "  ci-test         - Run CI test suite locally"
	@echo "  ci-lint         - Run CI lint suite locally"
	@echo "  release-snapshot- Build release snapshot with GoReleaser"
	@echo "  release-check   - Check GoReleaser configuration"

build:
	@echo "Building php-etymon..."
	@go build -o bin/php-etymon ./cmd/php-etymon

test:
	@echo "Running tests..."
	@go test -v -race ./...

lint:
	@echo "Running golangci-lint..."
	@golangci-lint run

fmt:
	@echo "Formatting code..."
	@gofmt -s -w .

vet:
	@echo "Running go vet..."
	@go vet ./...

staticcheck:
	@echo "Running staticcheck..."
	@staticcheck ./...

clean:
	@echo "Cleaning build artifacts..."
	@rm -rf bin/ dist/ coverage.txt coverage.html

install:
	@echo "Installing php-etymon..."
	@go install ./cmd/php-etymon

coverage:
	@echo "Generating coverage report..."
	@go test -coverprofile=coverage.txt ./...
	@go tool cover -html=coverage.txt -o coverage.html
	@echo "Coverage report generated: coverage.html"
	@go tool cover -func=coverage.txt | grep total

docker-build:
	@echo "Building Docker image..."
	@docker build -t php-etymon:latest .

docker-run:
	@echo "Running Docker container..."
	@docker run --rm -it php-etymon:latest --version

ci-test:
	@echo "Running CI test suite..."
	@go test -v -race -coverprofile=coverage.txt -covermode=atomic ./...

ci-lint:
	@echo "Running CI lint suite..."
	@golangci-lint run --timeout=5m
	@gofmt -s -l . | (! grep .)
	@go vet ./...

release-snapshot:
	@echo "Building release snapshot..."
	@goreleaser release --snapshot --clean --skip=publish

release-check:
	@echo "Checking GoReleaser configuration..."
	@goreleaser check
