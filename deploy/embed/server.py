"""Local multilingual embedding endpoint for the optional FAQ cache."""
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import numpy as np
import onnxruntime as ort
from tokenizers import Tokenizer

root = Path(os.getenv("MODEL_DIR", "/model"))
tokenizer = Tokenizer.from_file(str(root / "tokenizer.json"))
options = ort.SessionOptions()
options.intra_op_num_threads = 2
model = ort.InferenceSession(str(root / "model_quantized.onnx"), options,
                             providers=["CPUExecutionProvider"])


def embed(text):
    tokens = tokenizer.encode(text)
    if len(tokens.ids) > 128:
        raise ValueError("too long")
    inputs = {"input_ids": tokens.ids, "attention_mask": tokens.attention_mask,
              "token_type_ids": tokens.type_ids}
    feeds = {i.name: np.array([inputs[i.name]], dtype=np.int64) for i in model.get_inputs()}
    states = model.run(None, feeds)[0]
    vector = states[0].mean(axis=0)
    return (vector / np.linalg.norm(vector)).tolist()


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/v1/embeddings":
            return self.send_error(404)
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 4096:
                raise ValueError()
            text = json.loads(self.rfile.read(size))["input"]
            if not isinstance(text, str) or not text:
                raise ValueError()
            body = json.dumps({"data": [{"embedding": embed(text)}]}).encode()
        except (KeyError, ValueError, TypeError):
            return self.send_error(400)
        self.send_response(200)
        self.send_header("Content-Type","application/json")
        self.send_header("Content-Length",str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    HTTPServer((os.getenv("BIND","127.0.0.1"), 8091), Handler).serve_forever()
