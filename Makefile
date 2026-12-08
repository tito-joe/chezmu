PREFIX ?= $(HOME)/.local

# one static binary (pure Go, CGO off); runtime needs only git for versioning
chezmu: chezmu.go go.mod
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $@ .

# old C build, kept for comparison
archive/chezmu-c: archive/chezmu.c
	$(CC) -O2 -Wall -Wextra -o $@ archive/chezmu.c

install: chezmu
	install -d $(PREFIX)/bin
	install -m 755 chezmu $(PREFIX)/bin/chezmu

test: chezmu
	./test.sh

clean:
	rm -f chezmu

.PHONY: install test clean
