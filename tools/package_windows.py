"""Build an updater-compatible Windows ZIP from the three release binaries."""
import argparse
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile

from bundle_fonts import ROOT, bundle


def package(binaries, output, sevenzip):
    version = re.search(r'^version = "([\d.]+)"', (ROOT / "Cargo.toml").read_text(), re.M)[1]
    prefix = f"LoserPlayer-{version}-win-x64"
    output.parent.mkdir(parents=True, exist_ok=True)
    if output.exists():
        raise FileExistsError(output)
    with tempfile.TemporaryDirectory(dir=output.parent.resolve()) as tmp:
        stage = Path(tmp) / prefix
        (stage / "licenses").mkdir(parents=True)
        for name in ("LoserPlayer.exe", "libmpv-2.dll", "loser_net.dll"):
            shutil.copyfile(binaries / name, stage / name)
        for name in ("GPL-2", "GPL-3", "GO-NOTICES.txt", "go-sqlite3.txt"):
            shutil.copyfile(ROOT / "licenses" / name, stage / "licenses" / name)
        shutil.copyfile(ROOT / "ui/FONT-LICENSE.txt", stage / "licenses/FONT-LICENSE.txt")
        shutil.copyfile(ROOT / "ui/controls.lua", stage / "controls.lua")
        shutil.copyfile(ROOT / "README.md", stage / "README.md")
        # Older updaters only accept the original 12 paths. Include the MIT
        # notice in the dependency document and share a single font collection.
        notices = (ROOT / "THIRD-PARTY.md").read_text("utf-8")
        mit = (ROOT / "licenses/windows-rs.txt").read_text("utf-8")
        (stage / "THIRD-PARTY.md").write_text(
            f"{notices}\n## windows-rs\n\n~~~text\n{mit}\n~~~\n", "utf-8")
        bundle(stage / "fonts/wqy-zenhei.ttc")
        paths = sorted(p.relative_to(tmp).as_posix() for p in stage.rglob("*") if p.is_file())
        archive = Path(tmp) / "windows.zip"
        if sevenzip:
            subprocess.run([sevenzip, "a", "-tzip", "-mm=Deflate", "-mx=9", "-mfb=258",
                            "-mpass=8", "-mmt=2", "-bd", archive, *paths], cwd=tmp, check=True)
        else:
            with ZipFile(archive, "w", ZIP_DEFLATED, compresslevel=9) as z:
                for path in paths:
                    z.write(Path(tmp) / path, path)
        with ZipFile(archive) as z:
            if sorted(z.namelist()) != paths or z.testzip():
                raise ValueError("Invalid Windows ZIP")
        archive.rename(output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binaries", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--sevenzip", default=shutil.which("7z") or shutil.which("7zz"),
                        help="Path to 7-Zip (default: detect on PATH, then fall back to zipfile)")
    args = parser.parse_args()
    package(args.binaries, args.output, args.sevenzip)
