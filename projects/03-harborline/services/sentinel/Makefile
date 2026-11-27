.PHONY: run test vet docker demo

run:            ## start Sentinel on :8080 in demo mode
	go run ./cmd/sentinel

test:           ## unit + end-to-end tests with the race detector
	go test -race -count=1 ./...

vet:
	gofmt -l . && go vet ./...

docker:         ## build the production image
	docker build -t harborline/sentinel:dev .

demo:           ## run Sentinel and serve the demo page at http://localhost:5173/?live=1
	@echo "Open http://localhost:5173/?live=1"
	@(cd ../../demo && python3 -m http.server 5173 >/dev/null 2>&1 &) ; go run ./cmd/sentinel
