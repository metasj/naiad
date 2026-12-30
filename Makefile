.PHONY: build editor test

editor:
	cd ed && npm ci && npm run build

build:
	sh build.sh

test:
	go test -tags sqlite_fts5 ./...
	cd ed && npm test
