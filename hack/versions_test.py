#!/usr/bin/env python3
"""Unit tests for hack/versions.py with recorded API answers (no network).

Run: python3 hack/versions_test.py
"""
import datetime as dt
import json
import os
import re
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
sys.path.insert(0, HERE)
import versions  # noqa: E402

ANSWERS_PATH = os.path.join(HERE, "testdata", "versions", "answers.json")
REPORT_DATE = dt.date(2026, 12, 16)


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


def load_source():
    with open(ANSWERS_PATH, encoding="utf-8") as f:
        return versions.FixtureSource(json.load(f))


def part_from_image(canonical, name, pinned, **extra):
    p = {
        "id": f"image:{name}",
        "name": name,
        "kind": "image",
        "source": "charts/ambit/values.yaml",
        "field": name,
        "pinned": pinned,
        "pinned_version": None,
        "pinned_digest": extra.pop("digest", None),
        "line": None,
        "tag_note": None,
        "image_date": None,
        "upstream_repo": None,
        "newest_same_line": None,
        "newest_overall": None,
        "update_available": False,
        "advisories": [],
        "error": None,
        "_canonical": canonical,
    }
    p.update(extra)
    return p


class TestValuesImages(unittest.TestCase):
    def test_every_image_line_in_values_is_parsed(self):
        path = os.path.join(ROOT, "charts/ambit/values.yaml")
        text = read(path)
        # Independent detector: every `image:` line (inline or a map with repository/tag) and
        # every repository/tag/registry line directly under an image map.
        expected_lines = set()
        lines = text.splitlines()
        for i, raw in enumerate(lines):
            stripped = raw.strip()
            if not stripped or stripped.startswith("#"):
                continue
            m = re.match(r"^(\s*)image:\s*(.*)$", raw)
            if m:
                expected_lines.add(i + 1)
                rest = versions.strip_comment(m.group(2))
                if rest:
                    continue
                image_indent = len(m.group(1))
                j = i + 1
                while j < len(lines):
                    r = lines[j]
                    if not r.strip() or r.lstrip().startswith("#"):
                        j += 1
                        continue
                    ind = len(r) - len(r.lstrip(" "))
                    if ind <= image_indent:
                        break
                    key = r.strip().split(":", 1)[0].strip()
                    if key in ("repository", "tag", "registry"):
                        expected_lines.add(j + 1)
                    j += 1

        chart = read(os.path.join(ROOT, "charts/ambit/Chart.yaml"))
        app_version = versions.parse_chart_app_version(chart)
        parts = versions.parse_values_images(text, app_version=app_version)
        found_lines = set()
        for p in parts:
            found_lines.update(p["_source_lines"])
        self.assertEqual(
            expected_lines,
            found_lines,
            "every image line of values.yaml must be parsed; a difference means a new image "
            "form was added and parser need updates: expected %s found %s"
            % (sorted(expected_lines), sorted(found_lines)),
        )
        self.assertEqual(len(parts), 7)
        ids = {p["id"] for p in parts}
        self.assertIn("image:oauth.hydra.image", ids)
        self.assertIn("image:evidence.clickhouse.image", ids)
        self.assertIn("image:evidence.collector.image", ids)
        self.assertIn("image:limits.ratelimit.image", ids)
        self.assertIn("image:limits.valkey.image", ids)
        self.assertIn("image:console.image", ids)
        self.assertIn("image:dex.image", ids)

    def test_both_image_forms(self):
        text = read(os.path.join(ROOT, "charts/ambit/values.yaml"))
        parts = {p["id"]: p for p in versions.parse_values_images(text, app_version="0.0.1")}
        hydra = parts["image:oauth.hydra.image"]
        self.assertEqual(hydra["pinned"], "v26.2.0")
        self.assertEqual(
            hydra["pinned_digest"],
            "sha256:ff67c7fb5f95074fa53374d41151713554960504b340cd3f95b09e65deaea2a9",
        )
        self.assertEqual(hydra["_canonical"], "docker.io/oryd/hydra")
        dex = parts["image:dex.image"]
        self.assertEqual(dex["pinned"], "v2.45.1")
        self.assertEqual(dex["_canonical"], "ghcr.io/dexidp/dex")
        console = parts["image:console.image"]
        self.assertEqual(console["pinned"], "0.0.1")
        self.assertIn("tag is empty", console["pinned_note"])
        self.assertEqual(console["_canonical"], "ghcr.io/craftsman-apps/ambit-console")


class TestSameLine(unittest.TestCase):
    def test_clickhouse_same_line_takes_newest_26_3_not_26_8(self):
        src = load_source()
        rels = src.github_releases("ClickHouse/ClickHouse")
        same, overall = versions.select_newest(rels, versions.parse_version("26.3.36.6"), "26.3")
        self.assertIsNotNone(same)
        self.assertEqual(same["version"].normalized(), "26.3.77.6")
        self.assertEqual(same["tag_name"], "v26.3.77.6-lts")
        self.assertIsNotNone(overall)
        self.assertEqual(overall["version"].normalized(), "26.11.21.36")
        self.assertNotEqual(versions.line_of(same["version"]), "26.8")


class TestAdvisories(unittest.TestCase):
    def test_fixed_after_pin_has_day_zero_and_day_count(self):
        src = load_source()
        part = {
            "id": "chart:toolhive-operator",
            "name": "toolhive-operator chart",
            "kind": "chart",
            "source": "charts/ambit/Chart.yaml",
            "field": "dependencies.toolhive-operator.version",
            "pinned": "0.79.1",
            "_upstream_override": {"repo": "stacklok/toolhive"},
        }
        out = versions.assess_part(part, src, REPORT_DATE)
        self.assertIsNone(out["error"])
        self.assertEqual(out["newest_same_line"]["version"], "0.79.1")
        self.assertEqual(out["newest_overall"]["version"], "0.80.0")
        by_id = {a["id"]: a for a in out["advisories"]}
        self.assertIn("GHSA-xxj8-2394-p272", by_id)
        a = by_id["GHSA-xxj8-2394-p272"]
        self.assertEqual(a["severity"], "medium")
        self.assertEqual(a["fixed_version"], "0.80.0")
        self.assertEqual(a["fixed_release"], "v0.80.0")
        self.assertEqual(a["fixed_release_date"], "2026-12-14")
        self.assertEqual(a["day_zero"], "2026-12-14")
        self.assertEqual(a["status"], "fixed")
        self.assertEqual(a["days_since_day_zero"], 2)
        self.assertIsNone(a["waiting_since"])
        # The high advisory sorts before the medium one.
        self.assertEqual(out["advisories"][0]["severity"], "high")
        md = versions.render_markdown(
            {"generated_at": "2026-12-16T00:00:00Z", "parts": [out]}
        )
        self.assertIn("day 0 2026-12-14, 2 days since day 0", md)
        self.assertNotIn("does not apply", md)

    def test_no_fixed_release_is_waiting_since_advisory_date(self):
        src = load_source()
        part = part_from_image("docker.io/valkey/valkey", "valkey/valkey", "9.1.5")
        out = versions.assess_part(part, src, REPORT_DATE)
        self.assertIsNone(out["error"])
        by_id = {a["id"]: a for a in out["advisories"]}
        self.assertIn("GHSA-3cf8-frp8-89wv", by_id)
        # An advisory written as "X and above" is understood: 9.1.5 is not affected by it.
        self.assertNotIn("GHSA-9rfg-jx7v-52p6", by_id)
        a = by_id["GHSA-3cf8-frp8-89wv"]
        self.assertEqual(a["severity"], "high")
        self.assertIsNone(a["fixed_version"])
        self.assertIsNone(a["fixed_release"])
        self.assertIsNone(a["fixed_release_date"])
        self.assertEqual(a["status"], "waiting_on_upstream")
        self.assertEqual(a["waiting_since"], "2026-12-08")
        self.assertIsNone(a["days_since_day_zero"])
        md = versions.render_markdown(
            {"generated_at": "2026-12-16T00:00:00Z", "parts": [out]}
        )
        self.assertIn("waiting on upstream since 2026-12-08", md)

    def test_non_version_tag_shows_note_and_image_date(self):
        src = load_source()
        part = part_from_image(
            "docker.io/envoyproxy/ratelimit",
            "envoyproxy/ratelimit",
            "63c7e9cc",
            digest="sha256:f10186a0c94f339326015a955bf1ad5f694addef220b86d0f84e330fcc0f4939",
            _registry="docker.io",
            _registry_repo="envoyproxy/ratelimit",
        )
        out = versions.assess_part(part, src, REPORT_DATE)
        self.assertEqual(out["pinned_version"], None)
        self.assertEqual(out["tag_note"], "not a version tag")
        self.assertEqual(out["image_date"], "2026-09-28")
        self.assertIsNone(out["newest_same_line"])
        self.assertEqual(out["advisories"], [])
        md = versions.render_markdown(
            {"generated_at": "2026-12-16T00:00:00Z", "parts": [out]}
        )
        self.assertIn("not a version tag", md)
        self.assertIn("image date 2026-09-28", md)

    def test_osv_advisory_fixed_after_pin(self):
        src = load_source()
        part = {
            "id": "go:toolchain",
            "name": "Go toolchain",
            "kind": "go_version",
            "source": "go.mod",
            "field": "go",
            "pinned": "1.21.0",
            "_upstream_override": {
                "repo": "golang/go",
                "release_source": "go",
                "advisory_sources": ["osv"],
                "osv": {"package": "stdlib", "ecosystem": "Go"},
            },
        }
        out = versions.assess_part(part, src, REPORT_DATE)
        self.assertIsNone(out["error"])
        self.assertEqual(out["newest_same_line"]["version"], "1.21.1")
        by_id = {a["id"]: a for a in out["advisories"]}
        self.assertIn("GO-2023-2041", by_id)
        a = by_id["GO-2023-2041"]
        self.assertEqual(a["source"], "osv")
        self.assertEqual(a["fixed_version"], "1.21.1")
        self.assertEqual(a["fixed_release"], "go1.21.1")
        self.assertEqual(a["fixed_release_date"], "2023-09-06")
        self.assertEqual(a["status"], "fixed")


class TestSubchartAndOtherPins(unittest.TestCase):
    def test_subchart_images_from_recorded_chart_values(self):
        src = load_source()
        agw = versions.parse_subchart_images(
            "agentgateway",
            src.answers["subchart:agentgateway:v1.8.1"]["values"],
            src.answers["subchart:agentgateway:v1.8.1"]["chart_yaml"],
        )
        names = {p["_image_ref"] for p in agw}
        self.assertEqual(
            names,
            {
                "cr.agentgateway.dev/controller:v1.8.1",
                "cr.agentgateway.dev/agentgateway:v1.8.1",
            },
        )
        thv = versions.parse_subchart_images(
            "toolhive-operator",
            src.answers["subchart:toolhive-operator:0.79.1"]["values"],
            src.answers["subchart:toolhive-operator:0.79.1"]["chart_yaml"],
        )
        thv_refs = {p["_image_ref"] for p in thv}
        self.assertIn("ghcr.io/stacklok/toolhive/operator:v0.79.1", thv_refs)
        self.assertIn("ghcr.io/stacklok/toolhive/proxyrunner:v0.79.1", thv_refs)
        self.assertIn("ghcr.io/stacklok/toolhive/vmcp:v0.79.1", thv_refs)
        self.assertIn("ghcr.io/stacklok/thv-registry-api:v1.5.4", thv_refs)

    def test_other_pins_in_repo(self):
        deps = versions.parse_chart_dependencies(
            read(os.path.join(ROOT, "charts/ambit/Chart.yaml"))
        )
        versions_by_name = {d["name"]: d["version"] for d in deps}
        self.assertEqual(versions_by_name["agentgateway"], "v1.8.1")
        self.assertEqual(versions_by_name["toolhive-operator"], "0.79.1")
        mk = versions.parse_makefile_versions(read(os.path.join(ROOT, "Makefile")))
        self.assertEqual(mk["GATEWAY_API_VERSION"], "v1.7.0")
        self.assertEqual(mk["AGENTGATEWAY_VERSION"], "v1.8.1")
        self.assertEqual(mk["TOOLHIVE_VERSION"], "0.79.1")
        self.assertEqual(
            versions.parse_gomod_go(read(os.path.join(ROOT, "go.mod"))),
            "1.27.5",
        )
        docker = versions.parse_dockerfile_images(
            read(os.path.join(ROOT, "Dockerfile"))
        )
        self.assertEqual(
            [p["pinned"] for p in docker],
            ["26-alpine", "1.27.5", "nonroot"],
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
