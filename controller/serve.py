"""Side service of the adaptive gateway: metrics in, {"config", "confidence"} out.

CONTROLLER=rules  the if-rules with the thresholds of controller/model/rules.json (always confidence 1)
CONTROLLER=lgbm   the LightGBM model
The gateway needs the same answer 3 times in a row before it switches, and uses its fixed
configuration when this service is down, slow or unsure.
"""
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from features import NAMES

DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "model")


def read(name):
    with open(os.path.join(DIR, name), encoding="utf-8") as f:
        return json.load(f)


def make(kind):
    if kind == "rules":
        from rules import rule
        thresholds, labels = read("rules.json"), read("labels.json")
        return lambda m: (labels[rule(m, thresholds)], 1.0)
    if kind == "lgbm":
        import lightgbm as lgb
        model, classes = lgb.Booster(model_file=os.path.join(DIR, "model.txt")), read("classes.json")

        def decide(m):
            p = model.predict([[m[k] for k in NAMES]], num_threads=1)[0]
            return classes[int(p.argmax())], float(p.max())
        return decide
    raise SystemExit(f"unknown CONTROLLER {kind!r}")


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.reply(200, {"ok": True})

    def do_POST(self):
        try:
            config, confidence = self.server.decide(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
        except (KeyError, TypeError, ValueError) as e:
            return self.reply(400, {"error": str(e)})
        self.reply(200, {"config": config, "confidence": round(confidence, 3)})

    def reply(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    server = ThreadingHTTPServer(("", 9100), Handler)
    server.decide = make(os.environ.get("CONTROLLER", "rules"))
    print("ready", flush=True)
    server.serve_forever()
