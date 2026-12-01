default:
    @just --list

# Run all unit and testdata integration tests
test:
    go test -race -v ./...

# Run golangci-lint across the repository
lint:
    golangci-lint run ./...

# Build the plugin binary locally
build:
    go build -o ./.bin/buf-plugin-boundaries ./cmd/buf-plugin-boundaries

# Install the plugin binary into GOPATH/bin
install:
    go install ./cmd/buf-plugin-boundaries

# Keep go.mod and go.sum synchronized
mod-tidy:
    go mod tidy

# Test GoReleaser configuration without publishing
release-snapshot:
    goreleaser release --snapshot --clean
