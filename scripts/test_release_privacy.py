"""使用内存中的脱敏结果验证历史复核边界。"""

import unittest

from release_privacy import REVIEWED, review, status


class ReleasePrivacyTest(unittest.TestCase):
    def setUp(self):
        self.commits = {}
        self.items = []
        for commit, path, line, rule, fingerprint in REVIEWED:
            short = commit[:9]
            self.commits[short] = commit
            self.items.append(dict(commit=short, path=path, line=line, rule=rule,
                                   fingerprint=fingerprint, severity="critical"))
        self.scope = "range previous..head"

    def report(self, items):
        return dict(scope=self.scope, findings=items, counts=dict(critical=len(items), major=0, minor=0))

    def test_only_reviewed_history(self):
        report = self.report(self.items)
        counts, reviewed = review(report, self.commits, self.scope)
        self.assertEqual(len(reviewed), 3)
        self.assertEqual(report["counts"]["critical"], 3)
        self.assertEqual(status(counts, "major"), 0)

    def test_same_fixture_in_new_commit_or_at_another_location_blocks(self):
        for field, value in (("commit", "next"), ("path", "elsewhere"), ("line", 999),
                             ("rule", "different"), ("fingerprint", "different")):
            with self.subTest(field=field):
                item = {**self.items[0], field: value}
                counts, _ = review(self.report([item]), {**self.commits, "next": "f" * 40}, self.scope)
                self.assertEqual(status(counts, "critical"), 2)

    def test_unknown_or_ambiguous_commit_does_not_match(self):
        item = self.items[0]
        for commits in ({}, {item["commit"]: item["commit"] + "0" * 31}):
            counts, _ = review(self.report([item]), commits, self.scope)
            self.assertEqual(counts["critical"], 1)

    def test_scope_counts_and_other_severities_are_preserved(self):
        report = self.report(self.items)
        for scope in ("worktree", "staged", "range other..head"):
            with self.subTest(scope=scope), self.assertRaises(ValueError):
                review(report, self.commits, scope)
        report["counts"]["major"] = 1
        with self.assertRaises(ValueError):
            review(report, self.commits, self.scope)
        report["findings"].append({"severity": "major"})
        counts, _ = review(report, self.commits, self.scope)
        self.assertEqual(status(counts, "major"), 1)
        self.assertEqual(status(counts, "critical"), 0)
        self.assertEqual(status(dict(critical=0, major=0, minor=1), "minor"), 1)
