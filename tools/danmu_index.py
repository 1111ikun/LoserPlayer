"""Generate a local title-to-ID lookup from the public Bilibili PGC directory.

Run python3 tools/danmu_index.py [empty_or_resumable_cache_dir].
No login, cookies, library data, images, descriptions or comments are used.
"""
import gzip
import json
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
URL = "https://api.bilibili.com/pgc/season/index/result"
PAGE = 500


def entries(kind, page, cache):
    name = cache / f"pgc-{kind}-{page}.json" if cache else None
    if name and name.exists():
        return json.loads(name.read_bytes())
    url = f"{URL}?season_type={kind}&type=1&order=2&sort=0&page={page}&pagesize={PAGE}"
    time.sleep(1.5)
    req = urllib.request.Request(url, headers={
        "User-Agent": "1111ikun/LoserPlayer (https://github.com/1111ikun/LoserPlayer)"
    })
    with urllib.request.urlopen(req, timeout=30) as resp:
        data = json.load(resp)
    if data.get("code") != 0:
        raise RuntimeError(f"Public directory unavailable ({data.get('code')})")
    data = data["data"]
    if data["num"] != page or not data["list"]:
        raise RuntimeError("Incomplete page")
    rows = [(s["season_id"], s["media_id"], s["title"].strip()) for s in data["list"]]
    result = (data["total"], data["has_next"], rows)
    if name:
        name.write_text(json.dumps(result, ensure_ascii=False), encoding="utf-8")
    return result


def build(cache):
    if cache:
        cache.mkdir(exist_ok=True, parents=True)
    seasons = {}
    for kind in (5, 4, 1, 2, 3, 7):
        ids = set()
        for page in range(1, 101):
            total, more, rows = entries(kind, page, cache)
            for ss, md, title in rows:
                if ss > 0 and md > 0 and title and len(title) <= 150:
                    ids.add(ss)
                    seasons[ss] = dict(Season=ss, Media=md, Title=title, Movie=kind == 2)
            if not more:
                break
        print(f"Type {kind}: {len(ids)} of {total}", flush=True)
        if more or len(ids) < total * .97 or len(ids) < 100:
            raise RuntimeError("Incomplete directory, kept the previous index")
    payload = json.dumps([seasons[k] for k in sorted(seasons)],
                         ensure_ascii=False, separators=(",", ":")).encode()
    target = ROOT / "engine" / "danmu_index.json.gz"
    with target.open("wb") as stream, gzip.GzipFile(filename="", mode="wb", fileobj=stream, mtime=0) as out:
        out.write(payload)


if __name__ == "__main__":
    build(Path(sys.argv[1]) if len(sys.argv) > 1 else None)
