#!/usr/bin/env python3
"""Partition an ordinary go test -list inventory into exact -run selectors."""

import re
import sys


SHARDS = 20
TEST_NAME = re.compile(r"(?:Test|Example|Fuzz)\w*")


def plan(lines):
    names = set()
    for raw in lines:
        name = raw.strip()
        if not name or raw.startswith(("ok ", "ok\t")):
            continue
        if not TEST_NAME.fullmatch(name) or name in names:
            raise ValueError(f"unexpected or duplicate test inventory line: {name!r}")
        names.add(name)
    if not names:
        raise ValueError("empty profiled test inventory")
    ordered = sorted(names)
    return [ordered[index::SHARDS] for index in range(min(SHARDS, len(ordered)))]


def main():
    try:
        shards = plan(sys.stdin)
    except ValueError as exc:
        sys.exit(str(exc))
    for index, names in enumerate(shards, start=1):
        print(f"{index:02d}/{len(shards):02d}\t{len(names)}\t^({'|'.join(names)})$")


if __name__ == "__main__":
    main()
