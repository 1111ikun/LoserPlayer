"""Generate the offline emoji name table from Unicode CLDR 48, Unicode-3.0.

Run with the same fontTools installation as bundle_fonts.py. Only exact
short names for faces, emotions, gestures and animals are used. Ambiguous
names and search keywords are intentionally excluded.
"""
import base64
import hashlib
import io
import json
from pathlib import Path
import tarfile
from urllib.request import urlopen

from fontTools.ttLib import TTFont

ROOT = Path(__file__).resolve().parents[1]
SOURCE = 'https://registry.npmjs.org/cldr-annotations-full/-/cldr-annotations-full-48.0.0.tgz'
SHA512 = '7lQjJ3wu2IDz0ye5tXHiaIeDKcdM6/SgZwXO6vTu+A3NJ1SsKjKDF0kzghl3JgzoDP5ncxUKHTyMEKRIUTO5MQ=='


def build(data):
    if hashlib.sha512(data).digest() != base64.b64decode(SHA512):
        raise ValueError('Unexpected CLDR archive')
    with TTFont(ROOT / 'ui/NotoEmoji.ttf') as font:
        coverage = set(font.getBestCmap())
    names = {}
    with tarfile.open(fileobj=io.BytesIO(data), mode='r:gz') as archive:
        for language in ('zh', 'zh-Hant'):
            stream = archive.extractfile(f'package/annotations/{language}/annotations.json')
            entries = json.load(stream)['annotations']['annotations']
            keys = list(entries)
            for start, finish in [('😀', '💦'), ('👋', '💪'), ('🐵', '🦠')]:
                for icon in keys[keys.index(start):keys.index(finish)+1]:
                    if len(icon) != 1 or ord(icon) not in coverage:
                        continue
                    for name in entries[icon].get('tts', []):
                        if 2 <= len(name) <= 14 and name.isalpha():
                            names.setdefault(name, set()).add(icon)
    result = {name: next(iter(symbols)) for name, symbols in names.items() if len(symbols) == 1}
    target = ROOT / 'engine/danmu_names.json'
    target.write_text(json.dumps(result, ensure_ascii=False, indent=2, sort_keys=True)+'\n', 'utf-8')
    print(len(result), 'CLDR names')


if __name__ == '__main__':
    with urlopen(SOURCE, timeout=30) as stream:
        build(stream.read())
