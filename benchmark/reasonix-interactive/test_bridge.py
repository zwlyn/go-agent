import concurrent.futures
import hashlib
import json
from pathlib import Path
import tempfile
import threading
import time
import unittest
from unittest.mock import patch
import urllib.error
import urllib.request

import bridge
from bridge import Mailbox, MODEL, atomic_json


class BridgeTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.server = Mailbox(Path(self.temp.name) / "mailbox", timeout=0.8, max_rounds=3)
        self.addCleanup(self.server.server_close)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.addCleanup(self.server.shutdown)
        self.pool = concurrent.futures.ThreadPoolExecutor(max_workers=2)
        self.addCleanup(self.pool.shutdown)
        self.body = {"model": MODEL, "stream": True, "reasoning": {"effort": "high"}, "input": [{"role": "user", "content": "fixture"}], "tools": [{"type": "function", "name": "bash", "parameters": {"type": "object"}}]}

    def post(self, body=None, key=None):
        raw = json.dumps(self.body if body is None else body).encode()
        req = urllib.request.Request(f"http://127.0.0.1:{self.server.server_port}/v1/responses", raw, headers={"Authorization": "Bearer " + (self.server.key if key is None else key), "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=4) as r:
                return r.status, r.read()
        except urllib.error.HTTPError as e:
            return e.code, e.read()

    def read_request(self, number):
        p = self.server.directory / f"{number:03d}.request.json"
        deadline = time.monotonic() + 2
        while not p.exists():
            if time.monotonic() > deadline:
                self.fail("request not published")
            time.sleep(0.01)
        q = json.loads(p.read_text())
        raw = p.with_suffix(".raw")  # 001.request.raw
        self.assertEqual(q["request_sha256"], hashlib.sha256(raw.read_bytes()).hexdigest())
        return q

    def respond(self, number, reply):
        atomic_json(self.server.directory / f"{number:03d}.response.json", reply)

    def test_two_rounds_tool_then_final(self):
        fut = self.pool.submit(self.post)
        q = self.read_request(1)
        self.respond(1, {"request_sha256": q["request_sha256"], "text": "", "calls": [{"name": "bash", "arguments": {"command": "pwd"}}]})
        status, data = fut.result()
        self.assertEqual(status, 200)
        events = [json.loads(x[6:]) for x in data.decode().splitlines() if x.startswith("data: ")]
        out = events[-1]["response"]
        self.assertNotIn("usage", out)
        call = out["output"][0]
        self.assertEqual(json.loads(call["arguments"]), {"command": "pwd"})
        self.body["input"].extend([call, {"type": "function_call_output", "call_id": call["call_id"], "output": "/fixture"}])
        fut = self.pool.submit(self.post)
        q = self.read_request(2)
        self.assertEqual(q["request"]["input"][-1]["output"], "/fixture")
        self.respond(2, {"request_sha256": q["request_sha256"], "text": "done", "calls": []})
        status, data = fut.result()
        self.assertEqual(status, 200)
        self.assertIn(b'"delta": "done"', data)

    def test_terminal_event_reader_can_start_next_round_before_eof(self):
        # Match Reasonix: it stops scanning at response.completed, not EOF.
        def read_terminal():
            req = urllib.request.Request(f"http://127.0.0.1:{self.server.server_port}/v1/responses", json.dumps(self.body).encode(), headers={"Authorization": "Bearer " + self.server.key})
            with urllib.request.urlopen(req, timeout=4) as r:
                for line in r:
                    if line.startswith(b"data: ") and json.loads(line[6:])["type"] == "response.completed":
                        return
            self.fail("missing terminal event")

        entered = threading.Event()
        release = threading.Event()
        original = bridge.atomic_json

        def delayed(path, value):
            if path.name == "001.result.json":
                entered.set()
                if not release.wait(2):
                    raise OSError("test release timed out")
            original(path, value)

        with patch.object(bridge, "atomic_json", delayed):
            fut = self.pool.submit(read_terminal)
            q = self.read_request(1)
            self.respond(1, {"request_sha256": q["request_sha256"], "text": "done", "calls": []})
            fut.result(timeout=3)
            self.assertTrue(entered.wait(1))
            second = self.pool.submit(self.post)
            try:
                time.sleep(0.1)
                self.assertFalse(second.done())
            finally:
                release.set()
            q = self.read_request(2)
            self.respond(2, {"request_sha256": q["request_sha256"], "text": "done again", "calls": []})
            self.assertEqual(second.result()[0], 200)

    def test_wrong_digest_closes_run(self):
        fut = self.pool.submit(self.post)
        self.read_request(1)
        self.respond(1, {"request_sha256": "wrong", "text": "done", "calls": []})
        self.assertEqual(fut.result()[0], 400)
        self.assertEqual(self.post()[0], 409)

    def test_unadvertised_tool(self):
        fut = self.pool.submit(self.post)
        q = self.read_request(1)
        self.respond(1, {"request_sha256": q["request_sha256"], "text": "", "calls": [{"name": "unknown", "arguments": {}}]})
        self.assertEqual(fut.result()[0], 400)

    def test_auth_effort_and_stateful_rejected(self):
        self.assertEqual(self.post(key="wrong")[0], 403)
        self.assertEqual(self.post(dict(self.body, reasoning={"effort": "low"}))[0], 400)
        self.assertEqual(self.post(dict(self.body, previous_response_id="bad"))[0], 400)
        self.assertEqual(self.server.round, 0)

    def test_timeout_closes_run(self):
        self.assertEqual(self.post()[0], 408)
        self.assertEqual(self.post()[0], 409)

    def test_parallel_request_rejected(self):
        fut = self.pool.submit(self.post)
        q = self.read_request(1)
        self.assertEqual(self.post()[0], 409)
        self.respond(1, {"request_sha256": q["request_sha256"], "text": "done", "calls": []})
        self.assertEqual(fut.result()[0], 200)


if __name__ == "__main__":
    unittest.main()
