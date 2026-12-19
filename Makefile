.PHONY: run build test keys docker

# run: build and start the mock with the settings in .env
run: build
	set -a; [ -f .env ] && . ./.env; set +a; ./laukpauk-mock

build:
	go build -o laukpauk-mock .

test:
	go vet ./...
	go test ./...

# keys: DOKU's key pair for the mock (keys/doku_public.pem goes into the backend's DOKU_PUBLIC_KEY), and a key for the
# backend's DOKU_PRIVATE_KEY (the mock doesn't check the backend's signatures, but the backend needs a key to start)
keys:
	mkdir -p keys
	openssl genrsa -out keys/doku_private.pem 2048
	openssl rsa -in keys/doku_private.pem -pubout -out keys/doku_public.pem
	openssl genrsa -out keys/backend_private.pem 2048

docker:
	docker compose up --build
