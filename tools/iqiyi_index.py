"""Build the local iQIYI title index from public TV and animation catalogues.
Run with an optional empty or resumable cache directory. Store no descriptions,
video URLs, user-specific information or comments in the app.
"""
import datetime
import gzip
import json
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
URL = "https://pcw-api.iqiyi.com/search/recommend/list"


def page_rows(folder, channel, year, page):
    cache = folder / f"iq-{channel}-{year}-{page}.json" if folder else None
    if cache and cache.exists():
        return json.loads(cache.read_bytes())
    url = f"{URL}?channel_id={channel}&page_id={page}&ret_num=300"
    if year:
        url += f"&market_release_date_level={year}"
    time.sleep(4)
    req = urllib.request.Request(url, headers={
        "User-Agent": "1111ikun/LoserPlayer (https://github.com/1111ikun/LoserPlayer)"
    })
    for attempt in range(2):
        try:
            with urllib.request.urlopen(req, timeout=25) as response:
                payload = json.load(response)
            break
        except urllib.error.HTTPError:
            raise
        except (urllib.error.URLError, TimeoutError, ConnectionError):
            if attempt:
                raise
            time.sleep(8)
    if payload.get("code") != "A00000":
        if payload.get("code") == "A00003":
            print("Unavailable catalogue year", channel, year, flush=True)
            return False, []
        raise RuntimeError("Public catalogue unavailable")
    data = payload["data"]
    titles = []
    for row in data.get("list") or []:
        name = (row.get("name") or "").strip()
        code = str(row.get("albumId", ""))
        date = str(row.get("period", ""))[:4]
        if (name and len(name) <= 120 and code.isascii() and code.isdigit()
                and 0 < int(code) < 2**63 and str(row.get("channelId")) == str(channel)
                and not row.get("isAdvance") and int(row.get("latestOrder") or 0) > 0):
            titles.append(dict(ID=int(code), Title=name, Year=int(date) if date.isdigit() else 0))
    result = (data["has_next"], titles)
    if cache:
        cache.write_text(json.dumps(result, ensure_ascii=False), encoding="utf-8")
    return result


def build(folder):
    if folder:
        folder.mkdir(exist_ok=True, parents=True)
    albums = {}
    for channel in (2, 4):
        for year in (0, *range(datetime.date.today().year, 2009, -1)):
            for page in (1, 2):
                more, titles = page_rows(folder, channel, year, page)
                for item in titles:
                    albums.setdefault(item["ID"], item)
                if not more:
                    break
            print(channel, year, len(albums), flush=True)
    if len(albums) < 2000:
        raise RuntimeError("Incomplete catalogue, retaining the existing index")
    target = ROOT / "engine" / "iqiyi_index.json.gz"
    rows = [albums[i] for i in sorted(albums)]
    with target.open("wb") as stream, gzip.GzipFile(filename="", mode="wb", fileobj=stream, mtime=0) as out:
        out.write(json.dumps(rows, ensure_ascii=False, separators=(",", ":")).encode())


if __name__ == "__main__":
    build(Path(sys.argv[1]) if len(sys.argv) > 1 else None)
