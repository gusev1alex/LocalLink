"""Measure decoded frames on an opt-in LocalLink stream; never store the images."""
import argparse
import os
import subprocess as sp
import threading
import time

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--helper", required=True, help="LocalLink executable")
    p.add_argument("--host", required=True)
    p.add_argument("--mode", choices=("1080p60", "1440p165-main10", "1440p165-main10-from8"), default="1080p60")
    p.add_argument("--frames", type=int, default=300)
    p.add_argument("--ffmpeg", default="ffmpeg")
    a = p.parse_args()
    hevc = a.mode.startswith("1440")
    count = max(60, min(3000, a.frames))
    started = time.monotonic()
    client = sp.Popen([a.helper, "watch", a.host, a.mode],
                      stdout=sp.PIPE, stderr=sp.PIPE,
                      env={**os.environ, "LOCALLINK_VIDEO_REPORT": "1"})
    try:
        decoder = sp.Popen([a.ffmpeg, "-hide_banner", "-nostats", "-loglevel", "info",
                            "-stats_period", "0.12", "-progress", "pipe:1", "-probesize", "300000",
                            "-analyzeduration", "450000", "-hwaccel", "videotoolbox",
                            "-hwaccel_output_format", "videotoolbox", "-f", "hevc" if hevc else "h264",
                            "-i", "pipe:0", "-an", "-fps_mode", "passthrough", "-frames:v", str(count),
                            "-f", "null", "-"], stdin=client.stdout, stdout=sp.PIPE, stderr=sp.PIPE,
                           bufsize=1, text=True)
    except Exception:
        client.terminate()
        client.communicate(timeout=5)
        raise
    client.stdout.close()
    failures = []
    diagnostics = threading.Thread(target=lambda: failures.append(decoder.stderr.read()), daemon=True)
    diagnostics.start()
    timeout = threading.Timer(30, lambda: decoder.kill() if decoder.poll() is None else None)
    timeout.start()
    samples = []
    try:
        for line in decoder.stdout:
            if line.startswith("frame="):
                frames = int(line.split("=", 1)[1])
                if frames > 0 and (not samples or samples[-1][0] != frames):
                    samples.append((frames, time.monotonic()))
        decoder.wait()
        diagnostics.join(timeout=3)
    finally:
        timeout.cancel()
        if client.poll() is None:
            client.terminate()
        _, host_report = client.communicate(timeout=5)
    print(f"mode={a.mode} decoder_exit={decoder.returncode} decoded={samples[-1][0] if samples else 0}")
    if samples:
        print(f"first_progress_seconds={samples[0][1] - started:.2f} (not first frame at display)")
    steady = [x for x in samples if x[0] >= (75 if hevc else 25)]
    if len(steady) > 1:
        n = steady[-1][0] - steady[0][0]
        print(f"steady_frames={n} steady_decode_fps={n / (steady[-1][1] - steady[0][1]):.1f}")
    print(host_report.decode(errors="replace").strip())
    if failures:
        for line in failures[0].splitlines():
            if "Stream #0:0:" in line or "frame=" in line or "Error" in line or "failed" in line:
                print(line)
    return 0 if decoder.returncode == 0 and samples and samples[-1][0] >= count else 1

if __name__ == "__main__":
    raise SystemExit(main())
