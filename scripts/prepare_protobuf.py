"""Prepare Blink's protobuf framework before Xcode resolves TogoMosh."""

import fcntl
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile

NAME = "Protobuf_C_.xcframework"
URL = ("https://github.com/blinksh/protobuf-apple/releases/download/"
       "v3.21.1/Protobuf_C_-static.xcframework.zip")
ZIP_SHA = "a74e23890cf2093047544e18e999f493cf90be42a0ebd1bf5d4c0252d7cf377a"
# Hash of all files and link targets in the pinned archive after repair.
TREE_SHA = "7b718b5784e5b5a804b73af25f58dfff114b04e943aa274730b67a9a4ed3d8a0"
BROKEN = {
    Path(platform) / "Protobuf_C_.framework" / path: target
    for platform in ("macos-arm64_x86_64", "ios-arm64_x86_64-maccatalyst")
    for path, target in (
        ("PrivateHeaders", "Versions/A/PrivateHeaders"),
        ("Versions/A/Headers/Headers", "Versions/A/Headers"),
    )
}


def sha256(path):
    checksum = hashlib.sha256()
    with path.open("rb") as handle:
        for block in iter(lambda: handle.read(1024 * 1024), b""):
            checksum.update(block)
    return checksum.hexdigest()


def digest(root):
    checksum = hashlib.sha256()
    for path in sorted(root.rglob("*")):
        if path.is_symlink():
            tag = "link:" + os.readlink(path)
        elif path.is_dir():
            continue
        elif path.is_file():
            tag = sha256(path)
        else:
            raise ValueError(f"Unexpected entry in {NAME}")
        checksum.update(f"{path.relative_to(root)}\0{tag}\0".encode())
    return checksum.hexdigest()


def repair(root):
    # Xcode 27.3 rejects dangling links even in slices an iOS build never uses.
    dangling = {p.relative_to(root): os.readlink(p) for p in root.rglob("*")
                if p.is_symlink() and not p.exists()}
    if dangling != BROKEN:
        raise ValueError(f"Unexpected links in {NAME}")
    for path in dangling:
        (root / path).unlink()


def download(path):
    subprocess.run([
        "/usr/bin/curl", "-q", "--fail", "--location", "--silent", "--show-error",
        "--proto", "=https", "--proto-redir", "=https", "--max-time", "300",
        "--output", str(path), URL,
    ], check=True)


def prepare(base):
    if base.is_symlink():
        raise ValueError(f"Expected a local directory at {base}")
    base.mkdir(exist_ok=True)
    target = base / NAME
    with (base / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if target.is_symlink() or target.exists():
            if target.is_symlink() or not target.is_dir() or digest(target) != TREE_SHA:
                raise ValueError(f"Modified framework. Move {target} aside and retry.")
            return
        with tempfile.TemporaryDirectory(dir=base) as stage:
            archive = Path(stage) / "protobuf.zip"
            download(archive)
            if sha256(archive) != ZIP_SHA:
                raise ValueError("Blink protobuf archive checksum mismatch")
            subprocess.run(["/usr/bin/ditto", "-x", "-k", str(archive), stage], check=True)
            framework = Path(stage) / NAME
            repair(framework)
            if digest(framework) != TREE_SHA:
                raise ValueError("Prepared protobuf framework checksum mismatch")
            framework.rename(target)


if __name__ == "__main__":
    try:
        prepare(Path(__file__).resolve().parents[1] / "packages/TogoMosh/Artifacts")
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"Cannot prepare TogoMosh: {error}")
