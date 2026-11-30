.PHONY: train serve test card

train:          ## train from the seed into ./models and check the quality gates
	python3 -m harborline_scorer.train

card:           ## train and rewrite MODEL_CARD.md
	python3 -m harborline_scorer.train --card

serve:          ## serve on 127.0.0.1:8000 (trains first if no model)
	python3 -m harborline_scorer.server

test:
	python3 -m pytest -q
