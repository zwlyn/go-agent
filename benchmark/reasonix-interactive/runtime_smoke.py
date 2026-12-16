"""Deterministic transport smoke against a REAL frozen Reasonix CLI, not a model benchmark."""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import threading
import time

from bridge import Mailbox, MODEL, atomic_json


def wait_request(server, process, number, timeout=60):
    path = server.directory / f"{number:03d}.request.json"
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if path.exists():
            return json.loads(path.read_text(encoding="utf-8"))
        if process.poll() is not None:
            raise RuntimeError(f"CLI exited before round {number}: {process.returncode}")
        time.sleep(0.05)
    raise TimeoutError(f"no request in round {number}")


def configure(home, server):
    home.mkdir(mode=0o700)
    (home / ".env").write_text("BENCHMARK_BRIDGE_KEY=" + server.key + "\n", encoding="utf-8")
    os.chmod(home / ".env", 0o600)
    config = f'''default_model = "bridge/{MODEL}"

[[providers]]
name = "bridge"
kind = "responses"
base_url = "http://127.0.0.1:{server.server_port}/v1"
model = "{MODEL}"
api_key_env = "BENCHMARK_BRIDGE_KEY"
responses_mode = "stateless"
supported_efforts = ["high"]
context_window = 65536
max_output_tokens = 8192
idle_timeout_seconds = 120
web_search = false
'''
    (home / "config.toml").write_text(config, encoding="utf-8")


def smoke(binary, evidence):
    evidence.mkdir(mode=0o700, parents=True, exist_ok=False)
    with tempfile.TemporaryDirectory(prefix="reasonix-transport-") as root:
        root = Path(root)
        workspace = root / "workspace"
        workspace.mkdir()
        marker = "smoke-" + secrets.token_hex(16)
        (workspace / "marker.txt").write_text(marker + "\n", encoding="utf-8")
        server = Mailbox(root / "mailbox", timeout=60, max_rounds=4)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        process = None
        home = root / "reasonix-home"
        try:
            configure(home, server)
            # No ambient API keys or inherited proxy settings.
            env = {k: os.environ[k] for k in ("PATH", "LANG", "LC_ALL", "SYSTEMROOT") if k in os.environ}
            env.update({"HOME": str(root), "REASONIX_HOME": str(home), "REASONIX_RELEASE_CACHE_GUARD": "1", "NO_PROXY": "127.0.0.1,localhost"})
            prompt = "Use read_file to read marker.txt, then reply with the marker exactly. Do not modify any files."
            args = [str(binary.resolve()), "run", "--auto", "--model", f"bridge/{MODEL}", "--effort", "high", prompt]
            with (evidence / "stdout.log").open("wb") as stdout, (evidence / "stderr.log").open("wb") as stderr:
                process = subprocess.Popen(args, cwd=workspace, env=env, stdout=stdout, stderr=stderr)
                first = wait_request(server, process, 1)
                if not any(t.get("name") == "read_file" for t in first["request"].get("tools", [])):
                    raise RuntimeError("read_file not advertised by real runtime")
                atomic_json(server.directory / "001.response.json", {"request_sha256": first["request_sha256"], "text": "", "calls": [{"name": "read_file", "arguments": {"path": "marker.txt"}}]})
                second = wait_request(server, process, 2)
                history = second["request"]["input"]
                calls = {x.get("call_id") for x in history if x.get("type") == "function_call" and x.get("name") == "read_file"}
                if not any(x.get("type") == "function_call_output" and x.get("call_id") in calls and marker in json.dumps(x.get("output"), ensure_ascii=False) for x in history):
                    raise RuntimeError("actual read_file result not present in provider history")
                atomic_json(server.directory / "002.response.json", {"request_sha256": second["request_sha256"], "text": marker, "calls": []})
                if process.wait(timeout=60) != 0:
                    raise RuntimeError(f"CLI exit {process.returncode}")
            if server.round != 2:
                raise RuntimeError(f"expected two rounds, got {server.round}")
            if marker not in (evidence / "stdout.log").read_text(encoding="utf-8"):
                raise RuntimeError("final answer missing from CLI output")
            if (workspace / "marker.txt").read_text(encoding="utf-8") != marker + "\n":
                raise RuntimeError("read-only fixture changed")
            atomic_json(evidence / "report.json", {"kind": "deterministic_real_cli_transport_smoke", "passed": True, "model_inference": False, "requests": 2, "tool_calls": 1, "provider_usage": None})
        finally:
            if process is not None and process.poll() is None:
                process.kill()
                process.wait()
            server.shutdown()
            server.server_close()
            # Keep only evidence of the protocol, not the temporary key.
            for p in server.directory.iterdir():
                if p.name.endswith((".request.json", ".response.json", ".result.json", ".request.raw")):
                    (evidence / p.name).write_bytes(p.read_bytes())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--evidence", required=True, type=Path)
    a = parser.parse_args()
    smoke(a.binary, a.evidence)
