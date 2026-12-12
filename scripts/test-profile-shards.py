#!/usr/bin/env python3
"""Check the exact selectors used for profiled Durable shards."""

import re
import subprocess
import sys
import unittest
from pathlib import Path


PLANNER = Path(__file__).with_name("profile-shards.py")


def run(names):
    return subprocess.run(
        [sys.executable, PLANNER], input="\n".join(names),
        capture_output=True, text=True, check=False,
    )


class ProfileShardTest(unittest.TestCase):
    def test_exact_disjoint_inventory(self):
        names = [f"TestCase{i}" for i in range(411)] + ["Example", "TestΩ", "FuzzJSON"]
        expected = set(names)
        receipts = run(names + ["ok  \tgithub.com/rcarmo/go-ai/durable\t0.002s"])
        self.assertEqual(receipts.returncode, 0, receipts.stderr)
        self.assertEqual(receipts.stdout, run(list(reversed(names))).stdout)
        seen = set()
        lines = receipts.stdout.splitlines()
        self.assertEqual(len(lines), 20)
        for index, row in enumerate(lines, start=1):
            shard, count, selector = row.split("\t")
            self.assertEqual(shard, f"{index:02d}/20")
            picked = {name for name in names if re.search(selector, name)}
            self.assertEqual(len(picked), int(count))
            self.assertFalse(seen & picked)
            self.assertFalse(re.search(selector, "TestCase411"))
            seen |= picked
        self.assertEqual(seen, expected)

    def test_short_inventory_produces_no_empty_shard(self):
        results = run(["TestRun", "TestRunner"])
        self.assertEqual(results.returncode, 0, results.stderr)
        self.assertEqual(results.stdout.splitlines(), [
            "01/02\t1\t^(TestRun)$", "02/02\t1\t^(TestRunner)$",
        ])

    def test_invalid_inventory_is_an_error(self):
        for names in ([], ["TestOne", "TestOne"], ["Test.*"], ["unexpected message"]):
            with self.subTest(names=names):
                results = run(names)
                self.assertNotEqual(results.returncode, 0)
                self.assertEqual(results.stdout, "")


if __name__ == "__main__":
    unittest.main()
