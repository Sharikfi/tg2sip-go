.PHONY: test vet security build native proto

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

security:
	go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 -exclude-generated -exclude-dir=.claude -nosec-require-rules -nosec-require-justification ./...
	go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 -exclude-generated -exclude-dir=.claude -nosec-require-rules -nosec-require-justification -tags ntgcalls ./...
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -tags ntgcalls ./...

build:
	go build -trimpath -o bin/tg2sip ./cmd/tg2sip

native:
	CGO_ENABLED=1 go build -tags ntgcalls -trimpath -o bin/tg2sip ./cmd/tg2sip

proto:
	go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
	PATH="$(shell go env GOPATH)/bin:$$PATH" protoc -I . --go_out=. --go_opt=paths=source_relative api/tg2sip/v1/control.proto
