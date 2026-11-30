export PATH := env_var("PATH") + ":/snap/bin"

default:
    @just --list

# Install web dependencies when package.json changed
web-deps:
    cd web && ([ node_modules -nt package.json ] || npm install)

# Build the web client and the kk binary with the client embedded
build: web-deps
    cd web && npm run build
    go build -o kk ./app

# Run the test suite
test: build
    go test ./...

# Build, install to ~/.local/bin and start kk as a user service that rebuilds and restarts it when main moves
install: build
    deploy/install.sh
