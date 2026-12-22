.PHONY: check test build-nocgo test-race verify-nocgo-files cross-build native-smoke

check: test build-nocgo test-race verify-nocgo-files

test:
	CGO_ENABLED=0 go test -count=1 ./...

build-nocgo:
	CGO_ENABLED=0 go build ./...

test-race:
	go test -race -count=1 ./...

verify-nocgo-files:
	@sh scripts/verify-nocgo-files.sh

cross-build:
	@sh scripts/cross-build.sh

native-smoke:
	@sh scripts/native-smoke.sh
