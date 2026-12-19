.PHONY: run stop logs build test keys docker

PID_FILE ?= laukpauk-mock.pid
LOG_FILE ?= laukpauk-mock.log

# run: build, stop the running mock if any, then start it in the background (it reads .env itself); its pid goes to
# $(PID_FILE) and its output to $(LOG_FILE)
run: build stop
	nohup ./laukpauk-mock >> $(LOG_FILE) 2>&1 & echo $$! > $(PID_FILE)
	@sleep 1; if kill -0 $$(cat $(PID_FILE)) 2>/dev/null; then \
		echo "laukpauk-mock running (pid $$(cat $(PID_FILE))), log: $(LOG_FILE)"; \
	else \
		echo "laukpauk-mock failed to start:"; tail -n 20 $(LOG_FILE); rm -f $(PID_FILE); exit 1; \
	fi

# stop: stop the mock started by make run, if it is running
stop:
	@if [ -f $(PID_FILE) ] && kill -0 $$(cat $(PID_FILE)) 2>/dev/null; then \
		kill $$(cat $(PID_FILE)); \
		for i in 1 2 3 4 5 6 7 8 9 10; do kill -0 $$(cat $(PID_FILE)) 2>/dev/null || break; sleep 0.5; done; \
		kill -0 $$(cat $(PID_FILE)) 2>/dev/null && kill -9 $$(cat $(PID_FILE)) || true; \
		echo "laukpauk-mock stopped (pid $$(cat $(PID_FILE)))"; \
	fi
	@rm -f $(PID_FILE)

# logs: follow the mock's output
logs:
	tail -f $(LOG_FILE)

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
