.PHONY: build clean test test-db fmt lint docker-build run

BINARY  ?= show-and-tell-inbox
IMAGE   ?= ghcr.io/divmora/show-and-tell-inbox
VERSION ?= 0.0.0-dev
LDFLAGS := -s -w -X github.com/divmora/show-and-tell-inbox/internal/version.Version=$(VERSION)

build:
	@go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/inbox

clean:
	@rm -rf bin/ dist/ data/ coverage.out coverage.html

test:
	@go test -race ./...

# PostgreSQL integration tests against a throwaway container.
test-db:
	@docker run -d --rm --name sti-test-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=inbox -p 127.0.0.1:55437:5432 postgres:17 >/dev/null
	@until docker exec sti-test-pg pg_isready -U postgres -q; do sleep 1; done
	@INBOX_TEST_DATABASE_URL=postgres://postgres:test@127.0.0.1:55437/inbox go test -race -count=1 ./... ; s=$$?; docker stop sti-test-pg >/dev/null; exit $$s

fmt:
	@gofmt -w .

lint:
	@golangci-lint run ./... || go vet ./...

docker-build:
	@docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):dev .

run: build
	@./bin/$(BINARY) serve
