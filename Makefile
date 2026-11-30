.PHONY: build test vet fuzz check clean

FUZZTIME ?= 30s

# The command line as miner-cli (coder embeds the same build, see coder/scripts/buildtools).
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o miner-cli ./cmd

# Unit tests; only store/s3 needs Docker: its tests start a SeaweedFS container.
test:
	go test -count=1 -timeout 600s ./...

# go vet for this system and for the two the *_unix.go and *_windows.go files are written for.
vet:
	go vet ./...
	GOOS=linux go vet ./...
	GOOS=windows go vet ./...

# Every fuzz target for FUZZTIME, one at a time.
fuzz:
	for dir in $$(grep -rl --include='*_test.go' '^func Fuzz' . | xargs -n1 dirname | sort -u); do \
		for f in $$(grep -ho '^func Fuzz[A-Za-z0-9_]*' $$dir/*_test.go | cut -c6-); do \
			go test -run '^$$' -fuzz "^$$f\$$" -fuzztime $(FUZZTIME) $$dir || exit 1; \
		done; \
	done

# Everything AGENTS.md asks before finishing: formatting, vet for every system, the tests.
check:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	$(MAKE) vet test

clean:
	rm -f miner-cli coverage.out
