"""Export one LocalLink recording as a technical NDJSON journal."""
import argparse
from bisect import bisect_left
from collections import defaultdict
import gzip
import json
from pathlib import Path
import re

NS = 1_000_000_000
ID = re.compile(r"[a-f0-9]{32}")
EPOCH = re.compile(r"[a-f0-9]{16}")
ROLES = {"host", "mac-video", "mac-input", "mac-audio", "mac-mic",
         "app-video", "app-input", "app-audio", "app-mic"}


def near(anchors, timestamp):
    i = bisect_left(anchors, (timestamp,))
    return anchors[max(0, i - 2):i + 2]


def local_wall(anchors, timestamp):
    if not anchors:
        return None
    around = near(anchors, timestamp)
    mono, wall, span = min(around, key=lambda anchor: abs(timestamp - anchor[0]))
    age = abs(timestamp - mono)
    if age > 3 * NS:
        return None
    # Reject nearby discontinuities instead of propagating a stepped wall clock.
    if any(abs((w - wall) - (m - mono)) > 2_000_000 for m, w, _ in around):
        return None
    return wall + timestamp - mono, span + 100_000 + age // 10_000


def export(paths, session, output):
    groups = defaultdict(list)
    sessions = set()
    if len(paths) > 96 or any(p.is_symlink() for p in paths):
        raise ValueError("Invalid trace input")
    total = 0
    for path in sorted(set(paths)):
        stream = path.name.rsplit("-", 1)[0] if path.suffix == ".gz" else path.name
        opener = gzip.open if path.suffix == ".gz" else open
        with opener(path, "rt", encoding="utf-8") as src:
            for i, line in enumerate(src):
                total += 1
                if total > 500000 or i >= 180000 or len(line) > 1024:
                    raise ValueError("A trace exceeds its size limit")
                raw = json.loads(line)
                sid = raw.get("session")
                role, event = raw.get("role"), raw.get("event")
                if not isinstance(sid, str) or not ID.fullmatch(sid) or role not in ROLES:
                    raise ValueError("Invalid trace header")
                if session and sid != session:
                    continue
                if not isinstance(event, str) or not re.fullmatch(r"[a-z0-9_]{1,48}", event):
                    raise ValueError("Invalid event")
                row = {"session": sid, "role": role, "event": event}
                for key in ("mono_ns", "seq", "link", "a", "b", "c"):
                    if type(raw.get(key)) is int:
                        row[key] = raw[key]
                if "mono_ns" not in row:
                    raise ValueError("Missing monotonic timestamp")
                epoch = raw.get("epoch")
                if isinstance(epoch, str) and EPOCH.fullmatch(epoch):
                    row["epoch"] = epoch
                groups[stream].append(row)
                sessions.add(sid)
    if len(sessions) != 1:
        raise ValueError("Select exactly one recording ID")

    epochs_by_link = {}
    local = {}
    network_by_stream = {}
    network_by_epoch = defaultdict(list)
    for stream, events in groups.items():
        local[stream] = anchors = sorted(
            (e["mono_ns"], e["a"], e.get("b", 0))
            for e in events if e["event"] == "local_clock_anchor" and "a" in e)
        network_by_stream[stream] = network = []
        for e in events:
            epoch = e.get("epoch")
            link = e.get("link")
            if e["role"] == "host" and epoch and link:
                epochs_by_link.setdefault(link, set()).add(epoch)
            if e["event"] != "clock_sample" or not epoch:
                continue
            t, shift, uncertainty = e["mono_ns"], e.get("a", 0), e.get("b", 0)
            network.append((t, shift, uncertainty, epoch))
            mapped = local_wall(anchors, t)
            if mapped:
                wall, error = mapped
                network_by_epoch[epoch].append((wall, t + shift - wall, uncertainty + error))
        network.sort()
    for anchors in network_by_epoch.values():
        anchors.sort()

    rows = []
    sends = {}
    for i, (stream, events) in enumerate(groups.items(), 1):
        for row in events:
            t, link = row["mono_ns"], row.get("link")
            row["stream"] = i
            if row["role"] == "host":
                row.update(host_est_ns=t, clock_error_ns=0)
            else:
                epochs = epochs_by_link.get(link, set())
                expected = next(iter(epochs)) if len(epochs) == 1 else None
                candidates = [s for s in near(network_by_stream[stream], t)
                              if abs(t - s[0]) <= 5 * NS and (not expected or s[3] == expected)]
                if candidates:
                    at, shift, error, epoch = min(candidates, key=lambda s: s[2] + abs(t - s[0]) // 10_000)
                    row.update(host_est_ns=t + shift, clock_error_ns=error + abs(t - at) // 10_000, epoch=epoch)
                elif expected and (mapped := local_wall(local[stream], t)):
                    wall, local_error = mapped
                    peers = [s for s in near(network_by_epoch[expected], wall) if abs(wall - s[0]) <= 5 * NS]
                    if peers:
                        at, shift, error = min(peers, key=lambda s: s[2] + abs(wall - s[0]) // 10_000)
                        row.update(host_est_ns=wall + shift, clock_error_ns=error + local_error + abs(wall - at) // 10_000,
                                   epoch=expected, clock_method="mac_local_bridge")
            if row["event"] == "video_tx_au_end" and row.get("epoch") and row.get("seq"):
                sends[(row["epoch"], row["seq"])] = (row["mono_ns"], row.get("a"), row.get("b"))
            rows.append(row)
    for row in rows:
        if row["event"] == "video_rx_au_end" and "host_est_ns" in row:
            sent = sends.get((row.get("epoch"), row.get("seq")))
            if sent and sent[1:] == (row.get("a"), row.get("b")):
                row["au_boundary_delay_est_ns"] = row["host_est_ns"] - sent[0]
                row["au_boundary_delay_error_ns"] = row["clock_error_ns"]
        # These anchors are internal to export. The final file carries
        # monotonic and aligned relative time without local wall-clock dates.
        if row["event"] == "local_clock_anchor":
            row.pop("a", None)

    rows.sort(key=lambda r: (r.get("epoch", "~"), r.get("host_est_ns", r["mono_ns"]), r["stream"]))
    if output.suffix == ".gz":
        dst = gzip.open(output, "xt", encoding="utf-8", compresslevel=5)
    else:
        dst = output.open("x", encoding="utf-8")
    with dst:
        for row in rows:
            dst.write(json.dumps(row, separators=(",", ":")) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("files", nargs="*", type=Path)
    parser.add_argument("--session", type=str)
    parser.add_argument("--dir", action="append", type=Path, default=[])
    parser.add_argument("-o", "--output", required=True, type=Path)
    args = parser.parse_args()
    if args.session and not ID.fullmatch(args.session):
        parser.error("--session must be 32 lowercase hexadecimal characters")
    if args.dir and not args.session:
        parser.error("--dir requires --session")
    paths = args.files[:]
    for folder in args.dir:
        paths.extend(folder.glob(args.session + "-*.ndjson*"))
    if not paths or not all(path.is_file() for path in paths):
        parser.error("No valid trace files found")
    export(paths, args.session, args.output)


if __name__ == "__main__":
    main()
