"""Measure the Mac decode probe during actual TLS net.Pipe file payloads."""
import re
import subprocess
import sys
import time
from pathlib import Path

root = Path(sys.argv[1])
spans = {}
with subprocess.Popen(
    [str(root / 'transfer.test'), '-test.v', '-test.run=^TestGiBFileRoundTrip$'],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
) as test:
    for line in test.stdout:
        print(line, end='', flush=True)
        start = re.search(r'COPY_START ([12]) (\d+)', line)
        if start:
            number = start[1]
            codec = 'h264' if number == '1' else 'hevc'
            begin = time.time_ns()
            subprocess.run([str(root / 'probe'), str(root / ('fixture.' + codec)), codec], check=True)
            spans[number] = int(start[2]), begin, time.time_ns()
        end = re.search(r'COPY_END ([12]) (\d+)', line)
        if end:
            number = end[1]
            first, begin, finish = spans[number]
            last = int(end[2])
            if not first <= begin < finish <= last:
                raise RuntimeError('Probe not fully inside transfer interval')
            print(f'leg {number}: complete probe {(finish-begin)/1e6:.2f} ms '
                  f'inside payload interval {(last-first)/1e6:.2f} ms')
            spans[number] = True
    if test.wait() or spans != {'1': True, '2': True}:
        raise RuntimeError('Missing transfer or invalid probe')
