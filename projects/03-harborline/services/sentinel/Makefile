.PHONY: run test vet docker demo

SCORER_DIR := ../scorer

run:            ## start Sentinel on :8080 in demo mode (heuristic scoring)
	go run ./cmd/sentinel

test:           ## unit + end-to-end tests with the race detector
	go test -race -count=1 ./...

vet:
	gofmt -l . && go vet ./...

docker:         ## build the production image
	docker build -t harborline/sentinel:dev .

# Full stack: the Python model on :8000 (if scikit-learn is installed),
# Sentinel on :8080 pointed at it, and the demo page on :5173.
demo:
	@if python3 -c "import sklearn" 2>/dev/null; then \
		echo "Starting the risk model on :8000 (trains in a few seconds the first time)"; \
		(cd $(SCORER_DIR) && exec python3 -m harborline_scorer.server >/tmp/harborline-scorer.log 2>&1 &) ; \
		for i in $$(seq 60); do curl -sf localhost:8000/healthz >/dev/null && break; sleep 0.5; done; \
		echo "Open http://localhost:5173/?live=1"; \
		(cd ../../demo && python3 -m http.server 5173 >/dev/null 2>&1 &) ; \
		SCORER_URL=http://localhost:8000 go run ./cmd/sentinel; \
	else \
		echo "scikit-learn not found: running with the built-in heuristic. pip install -r $(SCORER_DIR)/requirements.txt for the model."; \
		echo "Open http://localhost:5173/?live=1"; \
		(cd ../../demo && python3 -m http.server 5173 >/dev/null 2>&1 &) ; \
		go run ./cmd/sentinel; \
	fi
