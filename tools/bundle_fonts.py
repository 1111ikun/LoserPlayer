"""Build the Windows libass font collection without changing the updater layout."""
import argparse
from pathlib import Path
from fontTools.ttLib import TTCollection, TTFont

ROOT = Path(__file__).resolve().parents[1]


def bundle(output):
    fonts = TTCollection(ROOT / 'ui/wqy-zenhei.ttc')
    emoji = TTFont(ROOT / 'ui/NotoEmoji.ttf', recalcTimestamp=False)
    fonts.fonts.append(emoji)
    for font in fonts:
        font.recalcTimestamp = False
    output.parent.mkdir(parents=True, exist_ok=True)
    fonts.save(output)
    with TTCollection(output) as result:
        assert result[-1]['name'].getDebugName(1) == 'Noto Emoji'
        assert ord('🙂') in result[-1].getBestCmap()
        assert ord('中') in result[0].getBestCmap()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('output', type=Path)
    bundle(parser.parse_args().output)
