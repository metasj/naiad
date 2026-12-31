.PHONY: build editor test

editor:
	cd ed && npm ci && npm run build

build: editor
	CGO_ENABLED=1 go build -tags sqlite_fts5,nethttpomithttp2 -o naiad .

test:
	go test -tags sqlite_fts5 ./...
	cd ed && npm test
