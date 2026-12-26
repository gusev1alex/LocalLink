"""Send a bounded movement pattern to an explicitly armed pointer-test window."""
import argparse
import json
import os
import select
import statistics
import subprocess
import time


def percentile(values, fraction):
    ordered = sorted(values)
    index = min(len(ordered) - 1, max(0, int(len(ordered) * fraction + .999) - 1))
    return ordered[index]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--helper", required=True)
    parser.add_argument("--host", required=True)
    parser.add_argument("--display-id", required=True, help="Stable source ID from authenticated host-status")
    parser.add_argument("--test-window-open", action="store_true", required=True)
    args = parser.parse_args()
    pin = os.environ.get("LOCALLINK_EXPECTED_PIN", "")
    if len(pin) != 64 or not args.test_window_open:
        parser.error("Set the known certificate pin and arm the isolated Windows test window.")
    status = json.loads(subprocess.check_output([args.helper, "host-status", args.host], timeout=6))
    if status.get("details", {}).get("active_source") != args.display_id or not status.get("input"):
        parser.error("The requested display is not the active, authenticated stream.")
    points = [(26000, 30000), (33000, 26000), (40000, 33000), (31000, 39000), (32768, 32768)]
    operations = [({"kind": "move", "x": x, "y": y}, .16) for x, y in points]
    for dx, dy in [(9, 0), (0, 9), (-9, 0), (0, -9)]:
        operations.extend(({"kind": "move-relative", "dx": dx, "dy": dy}, .025) for _ in range(12))
        operations.append(({"kind": "ping"}, .19))
    operations.append(({"kind": "move", "x": 32768, "y": 32768}, .10))
    child = subprocess.Popen([args.helper, "input", args.host, "--ack"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    assert child.stdin is not None and child.stdout is not None
    samples = []
    started = time.monotonic()
    try:
        for i, (event, pause) in enumerate(operations):
            now = time.monotonic()
            child.stdin.write((json.dumps(event, separators=(",", ":")) + "\n").encode())
            child.stdin.flush()
            if not select.select([child.stdout], [], [], 1.0)[0]:
                raise RuntimeError("The host did not acknowledge a test event.")
            reply = os.read(child.stdout.fileno(), 1)
            elapsed = (time.monotonic() - now) * 1000
            samples.append({"sequence": i, "event": event, "send_ms": (now - started) * 1000,
                            "ack_ms": elapsed, "accepted": reply == b"\n"})
            if reply != b"\n":
                raise RuntimeError("The host declined the test. Stop and verify the test window.")
            time.sleep(pause)
    finally:
        child.stdin.close()
        try:
            child.wait(timeout=2)
        except subprocess.TimeoutExpired:
            child.terminate()
            child.wait(timeout=3)
        ack = [s["ack_ms"] for s in samples if s["event"]["kind"] != "ping" and s["accepted"]]
        print(json.dumps({
            "samples": samples,
            "ack_p50_ms": statistics.median(ack) if ack else None,
            "ack_p95_ms": percentile(ack, .95) if ack else None,
        }, indent=2))


if __name__ == "__main__":
    main()
