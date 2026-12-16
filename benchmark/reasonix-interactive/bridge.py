"""Local, opt-in Responses mailbox transport for interactive benchmarks."""
import argparse
import hashlib
import hmac
import json
import os
from pathlib import Path
import secrets
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MAX_REQUEST = 16 << 20
MAX_REPLY = 256 << 10
MODEL = "gpt-6.2"


def atomic_json(path, value):
    tmp = path.with_name(path.name + ".tmp-" + secrets.token_hex(8))
    with tmp.open("x", encoding="utf-8") as f:
        json.dump(value, f, ensure_ascii=False, allow_nan=False)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


def validate_request(q):
    if not isinstance(q, dict) or q.get("model") != MODEL or q.get("stream") is not True:
        raise ValueError("expected GPT-6.2 streaming Responses request")
    if q.get("reasoning", {}).get("effort") != "high":
        raise ValueError("expected high reasoning effort")
    if q.get("previous_response_id") or not isinstance(q.get("input"), list):
        raise ValueError("full-history stateless input required")
    tools = q.get("tools", [])
    if not isinstance(tools, list) or any(not isinstance(t, dict) or t.get("type") != "function" or not isinstance(t.get("name"), str) for t in tools):
        raise ValueError("only advertised function tools supported")
    names = {t["name"] for t in tools}
    if len(names) != len(tools) or "" in names:
        raise ValueError("duplicate or empty tool names")
    return names


def validate_reply(reply, digest, names):
    if not isinstance(reply, dict) or set(reply) != {"request_sha256", "text", "calls"}:
        raise ValueError("invalid reply envelope")
    if reply["request_sha256"] != digest:
        raise ValueError("reply does not match request")
    text, calls = reply["text"], reply["calls"]
    if not isinstance(text, str) or not isinstance(calls, list) or len(calls) > 32 or not (text.strip() or calls):
        raise ValueError("empty or invalid response")
    for call in calls:
        if not isinstance(call, dict) or set(call) != {"name", "arguments"} or not isinstance(call["name"], str) or call["name"] not in names or not isinstance(call["arguments"], dict):
            raise ValueError("unadvertised tool or invalid arguments")
    return text, calls


def events(text, calls, run_id, number):
    prefix = f"{run_id}_{number}"
    output = []
    if text:
        item = {"id": "msg_" + prefix, "type": "message", "role": "assistant", "status": "completed", "content": [{"type": "output_text", "text": text, "annotations": []}]}
        output.append(item)
        yield {"type": "response.output_text.delta", "item_id": item["id"], "content_index": 0, "delta": text}
    for i, call in enumerate(calls):
        suffix = f"{prefix}_{i}"
        item = {"type": "function_call", "id": "fc_" + suffix, "call_id": "call_" + suffix, "name": call["name"], "arguments": json.dumps(call["arguments"], ensure_ascii=False, allow_nan=False), "status": "completed"}
        output.append(item)
        yield {"type": "response.output_item.added", "item": {k: v for k, v in item.items() if k not in {"arguments", "status"}}}
        yield {"type": "response.function_call_arguments.done", "item_id": item["id"], "arguments": item["arguments"]}
        yield {"type": "response.output_item.done", "item": item}
    # No API usage receipt exists for interactive inference. Never invent one.
    yield {"type": "response.completed", "response": {"id": "resp_" + prefix, "status": "completed", "model": MODEL, "output": output}}


class Mailbox(ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, directory, timeout=300, max_rounds=48):
        self.directory = Path(directory).resolve()
        self.directory.mkdir(mode=0o700, parents=False, exist_ok=False)
        self.timeout = timeout
        self.max_rounds = max_rounds
        self.key = secrets.token_urlsafe(32)
        self.run_id = secrets.token_hex(8)
        self.condition = threading.Condition()
        self.phase = "idle"
        self.round = 0
        self.failed = False
        super().__init__(("127.0.0.1", 0), Handler)
        atomic_json(self.directory / "connection.json", {"base_url": f"http://127.0.0.1:{self.server_port}/v1", "key": self.key, "model": MODEL, "effort": "high", "run_id": self.run_id})


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reject(self, code, message):
        payload = json.dumps({"error": {"message": message}}).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_POST(self):
        s = self.server
        self.connection.settimeout(15)
        if self.path != "/v1/responses" or not hmac.compare_digest(self.headers.get("Authorization", ""), "Bearer " + s.key):
            return self.reject(403, "forbidden")
        if self.headers.get("Transfer-Encoding"):
            return self.reject(400, "transfer encoding unsupported")
        try:
            n = int(self.headers.get("Content-Length", "0"))
            if not 0 < n <= MAX_REQUEST:
                raise ValueError("request length invalid")
            raw = self.rfile.read(n)
            if len(raw) != n:
                raise ValueError("incomplete request")
            q = json.loads(raw)
            names = validate_request(q)
        except (ValueError, TypeError, AttributeError, OSError):
            return self.reject(400, "invalid request")
        with s.condition:
            # A Responses reader may stop on the terminal SSE event before EOF.
            # Wait only for a completed response's bookkeeping, never another inference.
            if s.phase == "delivering":
                s.condition.wait_for(lambda: s.phase != "delivering", timeout=5)
            if s.phase != "idle":
                return self.reject(409, "another round pending")
            if s.failed or s.round >= s.max_rounds:
                return self.reject(409, "run closed")
            s.phase = "waiting"
            s.round += 1
            number = s.round
        try:
            digest = hashlib.sha256(raw).hexdigest()
            stem = s.directory / f"{number:03d}"
            request = stem.with_suffix(".request.json")
            # Save exact original bytes separately from the metadata.
            with stem.with_suffix(".request.raw").open("xb") as f:
                f.write(raw)
                f.flush()
                os.fsync(f.fileno())
            atomic_json(request, {"request_sha256": digest, "request": q})
            reply_path = stem.with_suffix(".response.json")
            started = time.monotonic()
            while not reply_path.exists():
                if time.monotonic() - started >= s.timeout:
                    s.failed = True
                    atomic_json(stem.with_suffix(".result.json"), {"status": "timeout", "request_sha256": digest})
                    return self.reject(408, "interactive response timeout")
                time.sleep(0.05)
            try:
                with reply_path.open("rb") as f:
                    data = f.read(MAX_REPLY + 1)
                if len(data) > MAX_REPLY:
                    raise ValueError("reply too large")
                text, calls = validate_reply(json.loads(data), digest, names)
                payload = b"".join(("data: " + json.dumps(e, ensure_ascii=False, allow_nan=False) + "\n\n").encode() for e in events(text, calls, s.run_id, number))
            except (ValueError, TypeError, OSError):
                s.failed = True
                atomic_json(stem.with_suffix(".result.json"), {"status": "rejected", "request_sha256": digest})
                return self.reject(400, "invalid interactive response")
            with s.condition:
                s.phase = "delivering"
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            # Close the HTTP/1.0 stream after bookkeeping.
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(payload)
            self.wfile.flush()
            atomic_json(stem.with_suffix(".result.json"), {"status": "delivered", "request_sha256": digest, "response_sha256": hashlib.sha256(data).hexdigest(), "request_bytes": len(raw), "tool_calls": len(calls), "bridge_wait_ms": round((time.monotonic() - started) * 1000), "provider_usage": None})
        except OSError:
            s.failed = True
        finally:
            with s.condition:
                s.phase = "idle"
                s.condition.notify_all()


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("directory", type=Path, help="new private mailbox outside agent workspace")
    p.add_argument("--timeout", type=float, default=300)
    p.add_argument("--max-rounds", type=int, default=48)
    a = p.parse_args()
    if not 0 < a.timeout <= 1800 or not 0 < a.max_rounds <= 1000:
        p.error("invalid limits")
    os.umask(0o077)
    with Mailbox(a.directory, a.timeout, a.max_rounds) as server:
        print(f"Ready: {server.directory / 'connection.json'}", flush=True)
        server.serve_forever()


if __name__ == "__main__":
    main()
