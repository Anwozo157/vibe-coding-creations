"""HTTP service Sentinel calls. Standard library only: nothing to install
beyond the model libraries, and nothing extra for a security review.

    python -m harborline_scorer.server            # :8000, trains first if no model
    SCORER_ADDR=127.0.0.1:9000 python -m harborline_scorer.server

POST /score   {"signal": {...}, "history": [...], "saved_addresses": [...], "findings": [...]}
GET  /healthz
GET  /model   version, SHA-256, training date, metrics
"""

from __future__ import annotations

import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from . import MODEL_ID
from .features import BadRequest, parse_request
from .model import Model, load, save, train

MAX_BODY = 1 << 20  # 1 MiB: a week of signals is a few KiB


def log(**fields) -> None:
    print(json.dumps({"ts": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), **fields}), flush=True)


def load_or_train(folder: Path) -> Model:
    try:
        return load(folder)
    except FileNotFoundError:
        log(msg="no model found, training one from the seed", folder=str(folder))
        model = train()
        save(model, folder)
        return load(folder)


def make_handler(model: Model):
    info = {"model": MODEL_ID, "sha256": model.sha256, "trained_at": model.trained_at, "seed": model.seed,
            "metrics": {k: v for k, v in model.metrics.items() if k != "per_story"}}

    class Handler(BaseHTTPRequestHandler):
        server_version = "harborline-scorer"
        sys_version = ""

        def _send(self, code: int, body: dict) -> None:
            data = json.dumps(body).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *args) -> None:  # replaced by structured logs
            pass

        def do_GET(self) -> None:
            if self.path == "/healthz":
                self._send(200, {"status": "ok", "model": MODEL_ID})
            elif self.path == "/model":
                self._send(200, info)
            else:
                self._send(404, {"error": "not found"})

        def do_POST(self) -> None:
            if self.path != "/score":
                return self._send(404, {"error": "not found"})
            t0 = time.perf_counter()
            try:
                length = int(self.headers.get("Content-Length") or 0)
                if length <= 0:
                    raise BadRequest("request body is empty")
                if length > MAX_BODY:
                    raise BadRequest("request body is larger than 1 MiB")
                try:
                    body = json.loads(self.rfile.read(length))
                except json.JSONDecodeError as exc:
                    raise BadRequest(f"invalid JSON: {exc.msg}") from exc
                result = model.score(parse_request(body))
            except BadRequest as exc:
                return self._send(400, {"error": str(exc)})
            except Exception as exc:  # never leak a stack trace to the caller
                log(level="error", msg="scoring failed", err=repr(exc))
                return self._send(500, {"error": "scoring failed"})
            ms = (time.perf_counter() - t0) * 1000
            log(msg="score", type=body["signal"].get("type"), risk=result["risk"], factors=result["top_factors"], ms=round(ms, 1))
            self._send(200, result)

    return Handler


def main() -> int:
    addr = os.environ.get("SCORER_ADDR", "127.0.0.1:8000")
    host, _, port = addr.rpartition(":")
    model = load_or_train(Path(os.environ.get("SCORER_MODELS", "models")))
    srv = ThreadingHTTPServer((host or "127.0.0.1", int(port)), make_handler(model))
    log(msg="scorer listening", addr=addr, model=MODEL_ID, sha256=model.sha256[:12])
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
