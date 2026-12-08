# archive: the old C version of chezmu

This is the older version of chezmu, written in C (`chezmu.c`, about 1,200 lines).
`chezmu-c` is its last build. It is kept for reference and comparison only.

The current version is the Go port in the parent folder (`../chezmu.go`). It does
everything this one does, plus `chezmu sync`. Fixes and new features go there, not here.

Build this one, if you need to: `make archive/chezmu-c` from the parent folder
(output: `archive/chezmu-c`), or `cc -O2 -o chezmu-c chezmu.c` in this folder.
