"""Build a compact, offline ID index. Usage: python3 tools/public_index.py [cache_dir].

Wikidata (CC0): https://www.wikidata.org/wiki/Wikidata:Licensing
bangumi-data (CC BY 4.0): https://github.com/bangumi-data/bangumi-data
Only identifiers and translated titles are retained. No comments or credentials.
"""
import gzip
import json
import sys
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET
from collections import defaultdict
from pathlib import Path


def get(name, url):
    path = Path(sys.argv[1]) / name if len(sys.argv) > 1 else None
    if path and path.is_file():
        return path.read_bytes()
    req = urllib.request.Request(url, headers={
        "User-Agent": "LoserPlayer/1.0.15 (https://github.com/1111ikun/LoserPlayer)"
    })
    with urllib.request.urlopen(req, timeout=90) as response:
        raw = response.read()
    if path:
        path.write_bytes(raw)
    return raw


def records(name, query):
    params = urllib.parse.urlencode(dict(format="xml", query=query))
    root = ET.fromstring(get(name, "https://query.wikidata.org/sparql?" + params))
    for row in root.findall(".//{*}result"):
        yield {b.get("name"): b[0].text for b in row}


def unique_ids(rows, key, value):
    ids = defaultdict(set)
    for row in rows:
        code = value(row)
        if code.isascii() and code.isdigit() and int(code) > 0:
            ids[key(row)].add(int(code))
    return {k: next(iter(v)) for k, v in ids.items() if len(v) == 1}


maze = unique_ids(records("wikimap", "SELECT ?tmdb ?maze WHERE { ?s wdt:P8600 ?maze; wdt:P4983 ?tmdb. }"),
                  lambda r: r["tmdb"], lambda r: r["maze"])
media = unique_ids(records("wikibili", 'SELECT ?id ?type ?md WHERE { ?s wdt:P5733 ?md. '
                           '{ ?s wdt:P4983 ?id. BIND("tv" AS ?type) } UNION '
                           '{ ?s wdt:P4947 ?id. BIND("movie" AS ?type) } }'),
                   lambda r: r["type"] + r["id"], lambda r: r["md"].removeprefix("md"))
shows = []
data = get("bgmdata", "https://cdn.jsdelivr.net/npm/bangumi-data@0.3.242/dist/data.json")
for work in json.loads(data)["items"]:
    ids = {s["id"] for s in work["sites"] if s["site"] == "bilibili" and s["id"].isdigit()}
    if len(ids) != 1:
        continue
    titles = work.get("titleTranslate", {})
    names = [s for lang in ("zh-Hans", "zh-Hant", "en") for s in titles.get(lang, [])]
    names.append(work["title"])
    shows.append(dict(ID=int(ids.pop()), Movie=work["type"] == "movie",
                      Title=list(dict.fromkeys(names)), Year=int((work.get("begin") or "0")[:4])))
if len(maze) < 20000 or len(shows) < 2000 or not media:
    raise RuntimeError("Incomplete upstream data, kept the existing index")
payload = json.dumps(dict(Maze=maze, Media=media, Shows=shows), ensure_ascii=False,
                     sort_keys=True, separators=(",", ":")).encode()
target = Path(__file__).resolve().parents[1] / "engine" / "public_index.json.gz"
with target.open("wb") as stream, gzip.GzipFile(filename="", mode="wb", fileobj=stream, mtime=0) as out:
    out.write(payload)
print(f"{len(maze)} TVmaze IDs, {len(media)} media IDs, {len(shows)} title records")
