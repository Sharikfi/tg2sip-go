.PHONY: test vet build native proto

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

build:
	go build -trimpath -o bin/tg2sip ./cmd/tg2sip

native:
	CGO_ENABLED=1 go build -tags ntgcalls -trimpath -o bin/tg2sip ./cmd/tg2sip

proto:
	go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
	PATH="$(shell go env GOPATH)/bin:$$PATH" protoc -I . --go_out=. --go_opt=paths=source_relative api/tg2sip/v1/control.proto
