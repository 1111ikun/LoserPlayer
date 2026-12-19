#!/usr/bin/env python3
"""Prepare, verify and publish the Windows and Android assets using Git over SSH."""
import argparse
import base64
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory
from zipfile import ZipFile

ROOT = Path(__file__).resolve().parents[1]
os.chdir(ROOT)
DIST = ROOT / "dist"
MANIFEST = "LoserPlayer.json"


def field(path, pattern):
    match = re.search(pattern, Path(path).read_text("utf-8"), re.M)
    if not match:
        raise SystemExit(f"Missing release field in {path}")
    return match[1]


REPO = field("engine/update.go", r'^const releasesRepo = "([\w.-]+/[\w.-]+)"')
REPO_ID = int(field("engine/update.go", r'^const releasesRepoID = (\d+)$'))
# 0.7.9 checks this signed field verbatim. The old name must never be used
# to push or download. New clients authenticate the stable repository ID.
LEGACY_REPO = "7817333-lab/LoserPlayer" if REPO_ID == 1503262019 else REPO
KEY = base64.b64decode(field("engine/update.go", r'^const releasesKey = "([A-Za-z0-9+/=]+)"'))
VERSION = field("engine/client.go", r'^const version = "(\d+\.\d+\.\d+)"')
ANDROID = field("android/app/build.gradle", r"versionName '(\d+\.\d+\.\d+)'")
TAG = "v" + VERSION
if ANDROID != VERSION or field("Cargo.toml", r'^version = "([^"]+)"') != VERSION:
    raise SystemExit("Version mismatch between Go, Cargo and Android")
FILES = {
    "Windows": f"LoserPlayer-{VERSION}-win-x64.zip",
    "Android Mobile": f"LoserPlayer-{ANDROID}-android-mobile.apk",
    "Android Pad": f"LoserPlayer-{ANDROID}-android-pad.apk",
    "Android TV": f"LoserPlayer-{ANDROID}-android-tv.apk",
}


def assets(files=FILES):
    result = {}
    for platform, name in files.items():
        path = DIST / name
        if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size < (100 << 20):
            raise SystemExit(f"Missing or unsupported release asset {name}")
        with ZipFile(path) as archive:
            if archive.testzip() is not None:
                raise SystemExit(f"Invalid archive {name}")
            if platform == "Windows":
                prefix = path.stem + "/"
                expected = {"LoserPlayer.exe", "libmpv-2.dll", "loser_net.dll", "controls.lua",
                            "fonts/wqy-zenhei.ttc", "README.md", "THIRD-PARTY.md",
                            "licenses/GPL-3", "licenses/GPL-2", "licenses/GO-NOTICES.txt",
                            "licenses/go-sqlite3.txt", "licenses/FONT-LICENSE.txt"}
                if sorted(archive.namelist()) != sorted(prefix + x for x in expected):
                    raise SystemExit("Unexpected Windows package layout")
            elif "AndroidManifest.xml" not in archive.namelist() or "classes.dex" not in archive.namelist():
                raise SystemExit("Invalid APK")
        digest = sha256()
        with path.open("rb") as stream:
            for chunk in iter(lambda: stream.read(1 << 20), b""):
                digest.update(chunk)
        result[platform] = dict(Name=name, Size=path.stat().st_size, SHA256=digest.hexdigest())
    return result


def prepare(args):
    key = args.key.expanduser().resolve()
    if ROOT in key.parents or key.stat().st_mode & 0o077:
        raise SystemExit("Keep the signing key outside this repository and readable only by its owner")
    pub = subprocess.check_output(["openssl", "pkey", "-in", key, "-pubout", "-outform", "DER"])
    if pub != bytes.fromhex("302a300506032b6570032100") + KEY:
        raise SystemExit("Signing key does not match the public key in the player")
    args.notes = args.notes.strip()
    if not 0 < len(args.notes.encode()) <= 4096:
        raise SystemExit("Release notes must fit in 4096 bytes")
    data = json.dumps(dict(Repository=LEGACY_REPO, RepositoryID=REPO_ID, SourceRepository=REPO,
                           Version=VERSION, Notes=args.notes, Files=assets()),
                      separators=(",", ":"), ensure_ascii=False).encode()
    with TemporaryDirectory() as work:
        message = Path(work) / "message"
        message.write_bytes(data)
        sig = subprocess.check_output(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey", key, "-in", message])
    env = dict(Data=base64.b64encode(data).decode(), Signature=base64.b64encode(sig).decode())
    (DIST / MANIFEST).write_text(json.dumps(env) + "\n", "ascii")


def verify():
    manifest = DIST / MANIFEST
    if manifest.is_symlink() or not manifest.is_file() or manifest.stat().st_size > 65536:
        raise SystemExit("Update manifest not found or too large")
    env = json.loads(manifest.read_text("ascii"))
    data = base64.b64decode(env["Data"], validate=True)
    with TemporaryDirectory() as work:
        pub, msg, sig = (Path(work) / name for name in ("public.der", "message", "sig"))
        pub.write_bytes(bytes.fromhex("302a300506032b6570032100") + KEY)
        msg.write_bytes(data)
        sig.write_bytes(base64.b64decode(env["Signature"], validate=True))
        subprocess.run(["openssl", "pkeyutl", "-verify", "-rawin", "-pubin", "-keyform", "DER",
                        "-inkey", pub, "-in", msg, "-sigfile", sig], check=True)
    desc = json.loads(data)
    # Pad shipped after v1.0.0 was signed. Preserve verification of that
    # immutable manifest. All future releases must include the Pad app.
    files = FILES
    if VERSION == "1.0.0" and "Android Pad" not in desc.get("Files", {}) and os.environ.get("GITHUB_ACTIONS") != "true":
        files = {k: v for k, v in FILES.items() if k != "Android Pad"}
    if (desc.get("Repository") != LEGACY_REPO or desc.get("RepositoryID") != REPO_ID
            or desc.get("SourceRepository") != REPO or desc.get("Version") != VERSION
            or desc.get("Files") != assets(files)):
        raise SystemExit("Manifest does not match this release")
    if os.environ.get("GITHUB_ACTIONS") == "true":
        if (os.environ["GITHUB_REF_NAME"] != TAG or os.environ["GITHUB_REPOSITORY"].lower() != REPO.lower()
                or os.environ["GITHUB_REPOSITORY_ID"] != str(REPO_ID)):
            raise SystemExit("Wrong repository or tag")
        if sorted(p.name for p in DIST.iterdir() if p.name != ".git") != sorted([MANIFEST, *FILES.values()]):
            raise SystemExit("Unexpected files in release input")
        Path(os.environ["RUNNER_TEMP"], "notes.md").write_text(desc["Notes"], "utf-8")
    print(f"Verified {REPO} {TAG} for {', '.join(files)}")


def git(*args, **kw):
    return subprocess.check_output(["git", *args], text=True, **kw).strip()


def publish():
    if git("remote", "get-url", "--push", "origin").lower() != ("git@github.com:" + REPO + ".git").lower():
        raise SystemExit("Origin does not match the GitHub release repository")
    if git("status", "--porcelain") or git("branch", "--show-current") != "main":
        raise SystemExit("Commit the player on main before publishing")
    if git("ls-remote", "origin", "refs/tags/" + TAG, "refs/heads/publish-" + TAG):
        raise SystemExit("Version already exists. Do not overwrite published tags")
    # No checkout, merge or permanent binary commits on main. The release job
    # removes its own temporary branch only after all assets have been published.
    with TemporaryDirectory() as work:
        index = dict(os.environ, GIT_INDEX_FILE=str(Path(work) / "index"))
        for name in [MANIFEST, *FILES.values()]:
            blob = git("hash-object", "-w", "--", str(DIST / name))
            git("update-index", "--add", "--cacheinfo", f"100644,{blob},{name}", env=index)
        tree = git("write-tree", env=index)
    commit = git("commit-tree", tree, "-m", f"Verified release inputs for {TAG}")
    subprocess.run(["git", "push", "--atomic", "origin", "HEAD:refs/heads/main",
                    "HEAD:refs/tags/" + TAG, commit + ":refs/heads/publish-" + TAG], check=True)


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    actions = cli.add_subparsers(dest="action", required=True)
    sign = actions.add_parser("prepare")
    sign.add_argument("--key", required=True, type=Path)
    sign.add_argument("--notes", required=True)
    actions.add_parser("verify")
    actions.add_parser("publish")
    opts = cli.parse_args()
    if opts.action == "prepare":
        prepare(opts)
    verify()
    if opts.action == "publish":
        publish()
