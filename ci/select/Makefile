BIN := bin/ci-select

.PHONY: all
all: build

.PHONY: build
build:
	go build -trimpath -o $(BIN) .

.PHONY: test
test:
	go test -count=1 ./...
	python3 -m unittest discover -s .

.PHONY: clean
clean:
	rm -rf bin
