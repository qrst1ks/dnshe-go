BINARY ?= dnshe-go
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build run test check fmt clean

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) .

run:
	go run . -l 127.0.0.1:9999 -c data/config.json

test:
	go test ./...

# 与 CI 保持一致：格式、vet、带竞态检测的测试。
check:
	@test -z "$$(gofmt -l .)" || { echo "以下文件未通过 gofmt："; gofmt -l .; exit 1; }
	go vet ./...
	go test -race -cover ./...

fmt:
	gofmt -w .

clean:
	rm -rf bin $(BINARY)
