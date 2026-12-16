"""Report Go profile line coverage without rounding or ignoring missed blocks.

Go reports instrumented source spans, not per-instruction lines. A line is
covered if a non-empty block containing it ran. Also require *every* non-empty
block, so an uncovered inline branch cannot pass on a covered line.
"""

from collections import defaultdict
from pathlib import Path
import re
import sys


def check(profile: Path) -> bool:
    blocks = defaultdict(int)
    with profile.open(encoding="utf-8") as stream:
        if not next(stream).startswith("mode: "):
            raise ValueError(f"Invalid Go coverage profile {profile}")
        for row in stream:
            match = re.fullmatch(r"(.+):(\d+)\.(\d+),(\d+)\.(\d+) (\d+) (\d+)", row.strip())
            if not match:
                raise ValueError(f"Malformed coverage record {row}")
            path, start, col, end, last_col, size, count = match.groups()
            if int(size):
                blocks[path, int(start), int(col), int(end), int(last_col)] += int(count)

    lines = defaultdict(set)
    covered = defaultdict(set)
    missing_blocks = 0
    for (path, start, col, end, last_col), count in sorted(blocks.items()):
        span = range(start, end + 1)
        lines[path].update(span)
        if count:
            covered[path].update(span)
        else:
            missing_blocks += 1
            print(f"Uncovered block {path}:{start}.{col},{end}.{last_col}")
    total = sum(map(len, lines.values()))
    hits = sum(map(len, covered.values()))
    if not total:
        raise ValueError(f"No coverage data in {profile}")
    print(f"{profile}: {hits}/{total} Go profile lines ({100 * hits / total:.2f}%), "
          f"{len(blocks) - missing_blocks}/{len(blocks)} executable blocks")
    return not missing_blocks


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit("Usage: python3 scripts/coverage.py PROFILE ...")
    results = [check(Path(path)) for path in sys.argv[1:]]
    sys.exit(0 if all(results) else 1)
