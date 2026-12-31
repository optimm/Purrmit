"""Download and verify allowlisted files from the pinned MLX Community model."""

import hashlib
from pathlib import Path
import subprocess

MODEL_REPO = "mlx-community/Qwen3.5-4B-4bit"
MODEL_REVISION = "0e7ffd5c629ef7719d4cbc04069232580bfa9d9c"
WEIGHTS = "model.safetensors"
# Hub LFS stores a SHA-256; ordinary files use Git blob hashes, including the header.
FILES = {
    "chat_template.jinja": (7756, "a585dec894e63da457d9440ec6aa7caa16d20860"),
    "config.json": (3366, "cb3e1a878a5c4a0505e0c9967da45820b2ca6bd3"),
    "model.safetensors.index.json": (101944, "40196ba58595ef9b3fad25a8a6daf3288b953c19"),
    "tokenizer.json": (19989343, "87a7830d63fcf43bf241c3c5242e96e62dd3fdc29224ca26fed8ea333db72de4"),
    "tokenizer_config.json": (1139, "a068e2468cff426a9b105006e74e044030a6faf4"),
    WEIGHTS: (3034300695, "5fb9acd0246866381cf8c5c354c6db1019f6498eec4ccb4f5edcc71ffeacb2db"),
}


def verify_file(path, size, expected):
    if path.is_symlink() or not path.is_file() or path.stat().st_size != size:
        raise ValueError(f"missing or incorrect size: {path}")
    if len(expected) == 40:
        digest = hashlib.sha1(f"blob {size}\0".encode(), usedforsecurity=False)
    else:
        digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    if digest.hexdigest() != expected:
        raise ValueError(f"checksum mismatch: {path}")


def verify_model(directory: Path, *, metadata_only=False, files=FILES):
    if directory.is_symlink() or not directory.is_dir():
        raise ValueError(f"missing or invalid model directory: {directory}")
    for path in directory.iterdir():
        if path.is_symlink() or (path.name not in files and path.name != WEIGHTS + ".part"):
            raise ValueError(f"unexpected file in model directory: {path}")
    for name, (size, checksum) in files.items():
        if name != WEIGHTS or not metadata_only:
            verify_file(directory / name, size, checksum)


def fetch_model(directory: Path, *, metadata_only=False, repo=MODEL_REPO, revision=MODEL_REVISION, files=FILES):
    if directory.is_symlink():
        raise ValueError(f"unexpected model directory symlink: {directory}")
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for name, (size, checksum) in files.items():
        if metadata_only and name == WEIGHTS:
            continue
        path = directory / name
        if path.is_symlink():
            raise ValueError(f"unexpected model file symlink: {path}")
        if not path.exists():
            temporary = path.with_suffix(path.suffix + ".part")
            if temporary.is_symlink() or (temporary.exists() and not temporary.is_file()):
                raise ValueError(f"invalid temporary model file: {temporary}")
            if not temporary.exists() or temporary.stat().st_size != size:
                print(f"Downloading {name} ({size:,} bytes)", flush=True)
                subprocess.run([
                    "curl", "-fL", "--no-progress-meter", "--proto", "=https",
                    "--proto-redir", "=https", "--retry", "2", "--connect-timeout", "15",
                    "--max-time", "1200", "--limit-rate", "12M",
                    f"https://huggingface.co/{repo}/resolve/{revision}/{name}",
                    "-o", str(temporary),
                ], check=True)
            verify_file(temporary, size, checksum)
            temporary.replace(path)
        else:
            verify_file(path, size, checksum)
        print(f"Verified {name}", flush=True)
