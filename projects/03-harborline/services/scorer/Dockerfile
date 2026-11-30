# Trains the model from its seed at build time, so no model file is ever downloaded.
FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir scikit-learn numpy joblib && useradd --uid 10001 scorer
COPY harborline_scorer ./harborline_scorer
RUN python -m harborline_scorer.train --out /app/models && chown -R scorer /app/models
USER scorer
ENV SCORER_ADDR=0.0.0.0:8000 SCORER_MODELS=/app/models
EXPOSE 8000
CMD ["python", "-m", "harborline_scorer.server"]
