"""Reject local build paths in distributables. This complements manual review."""
from pathlib import Path
import sys
import zipfile

def check(name, data):
    for marker in ("/Users/", "C:\\Users\\", "BEGIN PRIVATE KEY", "BEGIN OPENSSH PRIVATE KEY",
                   "github_pat_", "ghp_", "LOCALLINK_EXPECTED_PIN=" + "0"*32):
        for encoding in ("utf-8", "utf-16le"):
            if marker.lower().encode(encoding) in data.lower():
                raise SystemExit("Check private build data in " + name)

mac, windows, setup = map(Path, sys.argv[1:])
exe = setup.read_bytes()
check(setup.name, exe)
for package in (mac, windows):
    with zipfile.ZipFile(package) as archive:
        for member in archive.namelist():
            content = archive.read(member)
            check(member, content)
            if package == windows and member.endswith(".exe") and content not in exe:
                raise SystemExit("Installer differs from Windows archive")
        required=["OFL.txt","LICENSE-x-image.txt","LICENSE-x-text.txt"]
        if package==mac:
            required+=["LocalLink.icns","LocalLinkTemplate.png"]
            required+=["Fonts/PT_Serif-Web-"+style+".ttf" for style in ("Regular","Italic","Bold")]
        for item in required:
            if not any(path.endswith("/"+item) for path in archive.namelist()):
                raise SystemExit("Required asset missing: "+item)
        if package == windows:
            for name in ("COPYING.LGPLv2.1", "ffmpeg-8.0.1.tar.xz", "nv-codec-headers-13.0.19.0.tar.gz",
                         "ffmpeg-locallink-timings.patch", "build-windows-ffmpeg.sh", "THIRD-PARTY-NOTICES.md"):
                if not any(path.endswith("/"+name) for path in archive.namelist()):
                    raise SystemExit("Missing third-party material: " + name)
