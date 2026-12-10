.PHONY: check test build-nocgo test-race verify-nocgo-files

check: test build-nocgo test-race verify-nocgo-files

test:
	CGO_ENABLED=0 go test -count=1 ./...

build-nocgo:
	CGO_ENABLED=0 go build ./...

test-race:
	go test -race -count=1 ./...

verify-nocgo-files:
	@packages=$$(CGO_ENABLED=0 go list -test -deps -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' ./...) || exit $$?; \
	  test -z "$$packages" || exit 1; \
	  packages=$$(CGO_ENABLED=1 go list -test -deps -f '{{if not .Standard}}{{if .CgoFiles}}{{.ImportPath}}{{end}}{{end}}' ./...) || exit $$?; \
	  if [ -n "$$packages" ]; then printf '%s\n' "$$packages" >&2; exit 1; fi
