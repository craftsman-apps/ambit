#!/usr/bin/env python3
"""Unit tests for hack/versions.py using recorded API answers (no network).

Recorded answers live in hack/testdata/versions/ (see its README.md). The
tests also read the repository's real values.yaml, Chart.yaml, Makefile,
go.mod and Dockerfile, so a new pinned image line that the script does not
parse fails the tests.
"""
from __future__ import annotations

import datetime
import json
import re
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))
import versions as v  # noqa: E402

FIXTURES = HERE / "testdata" / "versions"
# A fixed copy of the repository files that the script reads (values.yaml, Chart.yaml, Makefile, go.mod, Dockerfile),
# so no test depends on the live pins or line numbers. LIVE_ROOT_SHAPE_TEST below reads the real ones.
FIXED_ROOT = FIXTURES / "repo"


def load(name: str):
    return json.loads((FIXTURES / name).read_text())


def text(name: str) -> str:
    return (FIXTURES / name).read_text()


CHART_FILES = {
    "agentgateway": (text("subchart_agentgateway_chart.yaml"), text("subchart_agentgateway_values.yaml")),
    "toolhive-operator": (text("subchart_toolhive_chart.yaml"), text("subchart_toolhive_values.yaml")),
}


class FixtureSources(v.Sources):
    """Recorded API answers; any request without a fixture fails the test."""

    def __init__(self, *, releases=None, advisories=None, tags=None, go_html=None, osv=None):
        self._releases = releases or {}
        self._advisories = advisories or {}
        self._tags = tags or {}
        self._go_html = go_html
        self._osv = osv or {}

    def github_releases(self, repo):
        if repo not in self._releases:
            raise AssertionError(f"no recorded releases for {repo}")
        return self._releases[repo]

    def github_release_by_tag(self, repo, tag):
        return None

    def github_advisories(self, repo):
        if repo not in self._advisories:
            raise AssertionError(f"no recorded advisories for {repo}")
        return self._advisories[repo]

    def docker_tag(self, repo, tag):
        key = (repo, tag)
        if key not in self._tags:
            raise AssertionError(f"no recorded Docker Hub tag for {repo}:{tag}")
        return self._tags[key]

    def osv_query(self, ecosystem, package, version):
        key = (ecosystem, package, version)
        if key not in self._osv:
            raise AssertionError(f"no recorded OSV answer for {key}")
        return self._osv[key]

    def go_releases_html(self):
        if self._go_html is None:
            raise AssertionError("no recorded Go release page")
        return self._go_html

    def oci_tags(self, registry, repository):
        raise AssertionError("no OCI tags fixture requested")

    def oci_image_created(self, registry, repository, ref):
        return None


def toolhive_sources() -> FixtureSources:
    return FixtureSources(
        releases={"stacklok/toolhive": load("toolhive_releases.json")},
        advisories={"stacklok/toolhive": load("toolhive_advisories.json")},
    )


def valkey_sources() -> FixtureSources:
    return FixtureSources(
        releases={"valkey-io/valkey": load("valkey_releases.json")},
        advisories={"valkey-io/valkey": load("valkey_advisories.json")},
    )


TODAY = datetime.date(2026, 12, 16)


def detected_values_image_lines(root: Path = FIXED_ROOT) -> set[int]:
    """Independent scan of values.yaml: every pinned image line, both forms."""
    lines = (root / "charts/ambit/values.yaml").read_text().splitlines()
    found: set[int] = set()
    image_block_indent: int | None = None
    for i, raw in enumerate(lines, 1):
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        if image_block_indent is not None and indent <= image_block_indent:
            image_block_indent = None
        m = re.match(r"^\s*image:\s*(.*)$", raw)
        if m:
            value = m.group(1).strip()
            if value and not value.startswith(("#", "{", "[", "|", ">")):
                found.add(i)
            elif not value or value.startswith("#"):
                image_block_indent = indent
            continue
        if image_block_indent is not None and indent > image_block_indent:
            m = re.match(r"^\s*repository:\s*\S+", raw)
            if m:
                found.add(i)
    return found


class ParsingTests(unittest.TestCase):
    def test_image_forms_and_every_image_line(self):
        parts = v.value_images((FIXED_ROOT / "charts/ambit/values.yaml").read_text(), "charts/ambit/values.yaml", "0.0.1")
        self.assertEqual(len(parts), 7)
        by_id = {p.id: p for p in parts}
        self.assertEqual(by_id["image:docker.io/oryd/hydra"].pinned, "v26.2.0")
        self.assertEqual(by_id["image:docker.io/oryd/hydra"].pinned_version.display(), "26.2.0")
        self.assertEqual(by_id["image:docker.io/clickhouse/clickhouse-server"].pinned, "26.3.36.6")
        self.assertEqual(by_id["image:docker.io/otel/opentelemetry-collector-contrib"].pinned_version.display(), "0.167.0")
        self.assertEqual(by_id["image:docker.io/valkey/valkey"].pinned, "9.1.5")
        self.assertEqual(by_id["image:ghcr.io/dexidp/dex"].pinned, "v2.45.1")
        self.assertEqual(by_id["image:ghcr.io/dexidp/dex"].source, "charts/ambit/values.yaml:652")
        self.assertEqual(by_id["image:ghcr.io/craftsman-apps/ambit-console"].pinned, "0.0.1")
        self.assertEqual(by_id["image:ghcr.io/craftsman-apps/ambit-console"].source, "charts/ambit/values.yaml:44")
        ratelimit = by_id["image:docker.io/envoyproxy/ratelimit"]
        self.assertTrue(ratelimit.not_version_tag)
        self.assertEqual(ratelimit.pinned, "63c7e9cc")
        parsed_lines = {int(p.source.rsplit(":", 1)[1]) for p in parts}
        self.assertEqual(parsed_lines, detected_values_image_lines())

    def test_subchart_images(self):
        parts = v.subchart_images(
            text("subchart_agentgateway_chart.yaml"), text("subchart_agentgateway_values.yaml"), "agentgateway-v1.8.1.tgz"
        )
        got = {p.id: p.pinned for p in parts}
        self.assertEqual(got, {
            "image:cr.agentgateway.dev/controller": "v1.8.1",
            "image:cr.agentgateway.dev/agentgateway": "v1.8.1",
        })
        parts = v.subchart_images(
            text("subchart_toolhive_chart.yaml"), text("subchart_toolhive_values.yaml"), "toolhive-operator-0.79.1.tgz"
        )
        got = {p.id: p.pinned for p in parts}
        self.assertEqual(got, {
            "image:ghcr.io/stacklok/toolhive/operator": "v0.79.1",
            "image:ghcr.io/stacklok/toolhive/proxyrunner": "v0.79.1",
            "image:ghcr.io/stacklok/toolhive/vmcp": "v0.79.1",
            "image:ghcr.io/stacklok/thv-registry-api": "v1.5.4",
        })

    def test_discover_parts_covers_all_sources(self):
        parts = v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)
        self.assertEqual(len(parts), len({p.id for p in parts}), "each part must appear once")
        ids = {p.id: p for p in parts}
        self.assertIn("chart:agentgateway", ids)
        self.assertIn("chart:toolhive-operator", ids)
        self.assertEqual(ids["chart:agentgateway"].pinned, "v1.8.1")
        self.assertEqual(ids["chart:toolhive-operator"].pinned, "0.79.1")
        self.assertEqual(ids["crds:gateway-api"].pinned, "v1.7.0")
        self.assertEqual(ids["crds:agentgateway"].pinned, "v1.8.1")
        self.assertEqual(ids["crds:toolhive"].pinned, "0.79.1")
        self.assertEqual(ids["toolchain:go"].pinned, "1.27.5")
        self.assertEqual(ids["base-image:docker.io/library/node"].pinned, "26-alpine")
        self.assertEqual(ids["base-image:docker.io/library/node"].pinned_version.display(), "26")
        self.assertEqual(ids["base-image:docker.io/library/golang"].pinned, "1.27.5")
        self.assertTrue(ids["base-image:gcr.io/distroless/static-debian13"].not_version_tag)
        self.assertEqual(len([p for p in parts if p.id.startswith("image:")]), 13)

    def test_image_ref_parsing(self):
        ref = v.parse_image_ref("oryd/hydra:v26.2.0@sha256:abc")
        self.assertEqual((ref.registry, ref.repository, ref.tag, ref.digest), ("docker.io", "oryd/hydra", "v26.2.0", "sha256:abc"))
        ref = v.parse_image_ref("node:26-alpine@sha256:abc")
        self.assertEqual((ref.registry, ref.repository, ref.tag, ref.variant), ("docker.io", "library/node", "26-alpine", "alpine"))
        self.assertEqual(ref.parsed.nums, (26,))
        self.assertEqual(v.parse_version("v26.3.77.6-lts").channel, "lts")
        self.assertEqual(v.parse_version("v26.3.77.6-lts").display(), "26.3.77.6")
        self.assertIsNone(v.parse_version("63c7e9cc"))


class SelectionTests(unittest.TestCase):
    def test_clickhouse_same_line_not_newer_minor(self):
        releases = v.normalize_github_releases(load("clickhouse_releases.json"))
        pin = v.parse_version("26.3.36.6")
        same = v.select_same_line(releases, pin)
        self.assertIsNotNone(same)
        self.assertEqual(same.version, "26.3.77.6")
        self.assertTrue(same.version.startswith("26.3."))
        self.assertNotIn("26.8", same.version)
        newest = v.select_newest(releases)
        self.assertEqual(newest.version, "26.11.21.36")

    def test_pin_release_date_from_recorded_tag(self):
        releases = v.normalize_github_releases(load("clickhouse_releases.json"))
        pin = v.parse_version("26.3.36.6")
        part = v.Part(id="image:docker.io/clickhouse/clickhouse-server", name="ClickHouse server", kind="image",
                      source="charts/ambit/values.yaml:407", pinned="26.3.36.6", registry="docker.io",
                      repository="clickhouse/clickhouse-server", tag="26.3.36.6", pinned_version=pin,
                      github="ClickHouse/ClickHouse")
        class PinSources(FixtureSources):
            def github_release_by_tag(self, repo, tag):
                if repo == "ClickHouse/ClickHouse" and tag == "v26.3.36.6-lts":
                    return load("clickhouse_release_pin.json")
                return None
        # The recorded first page does not contain 26.3.36.6; the exact tag lookup gives its date.
        sources = PinSources(
            releases={"ClickHouse/ClickHouse": load("clickhouse_releases.json")},
            advisories={"ClickHouse/ClickHouse": []},
        )
        v.enrich_part(part, sources, TODAY)
        self.assertEqual(part.pinned_date, "2026-09-29")
        self.assertEqual(part.same_line["version"], "26.3.77.6")
        self.assertEqual(part.newest["version"], "26.11.21.36")


class OverrideTests(unittest.TestCase):
    def test_parent_values_override_the_subchart_image(self):
        import shutil, tempfile
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "repo"
            shutil.copytree(FIXED_ROOT, root)
            values = root / "charts/ambit/values.yaml"
            text = values.read_text()
            old = "toolhive-operator:\n  operator:\n    features:\n"
            new = ("toolhive-operator:\n  operator:\n"
                   "    image: ghcr.io/stacklok/toolhive/operator:v0.80.0\n"
                   "    features:\n")
            self.assertIn(old, text)
            text = text.replace(old, new, 1)
            anchor = "      allowedNamespaces: [ambit-system]\n\n# Passed to the agentgateway subchart"
            self.assertIn(anchor, text)
            text = text.replace(anchor, "      allowedNamespaces: [ambit-system]\n  registryAPI:\n    image: ghcr.io/stacklok/thv-registry-api:v1.9.0\n\n# Passed to the agentgateway subchart", 1)
            values.write_text(text)
            parts = v.discover_parts(root, chart_files=CHART_FILES)
            self.assertEqual(len(parts), len({p.id for p in parts}), "each part must appear once")
            by_id = {p.id: p for p in parts}
            self.assertEqual(by_id["image:ghcr.io/stacklok/thv-registry-api"].pinned, "v1.9.0")
            self.assertTrue(by_id["image:ghcr.io/stacklok/thv-registry-api"].source.startswith("charts/ambit/values.yaml:"))
            self.assertEqual(by_id["image:ghcr.io/stacklok/toolhive/operator"].pinned, "v0.80.0")
            self.assertTrue(by_id["image:ghcr.io/stacklok/toolhive/operator"].source.startswith("charts/ambit/values.yaml:"))


class AdvisoryTests(unittest.TestCase):
    def test_fixed_after_pin_has_day0_and_days(self):
        parts = {p.id: p for p in v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)}
        part = v.enrich_part(parts["chart:toolhive-operator"], toolhive_sources(), TODAY)
        ids = {a["id"]: a for a in part.advisories}
        self.assertEqual(len(ids), 10)
        adv = ids["GHSA-334m-3rf4-h39h"]
        self.assertEqual(adv["severity"], "high")
        self.assertEqual(adv["published"], "2026-12-14")
        self.assertEqual(adv["fixed_version"], "0.80.0")
        self.assertEqual(adv["fixed_release"], "v0.80.0")
        self.assertEqual(adv["day0"], "2026-12-14")
        self.assertEqual(adv["days_since_day0"], 2)
        self.assertIsNone(adv["waiting_on_upstream_since"])
        # An advisory already fixed before the pin is not listed.
        self.assertNotIn("GHSA-885j-5mwp-7xpx", ids)
        md = v.render_markdown([part], TODAY)
        self.assertIn("GHSA-334m-3rf4-h39h", md)
        self.assertIn("2 days since day 0", md)

    def test_no_fixed_release_waits_since_publish_date(self):
        # Same recorded Valkey answers against an older pin (9.1.4, released 2026-11-18):
        # the 2026-12-08 advisories have no fixed version yet.
        part = v.Part(
            id="image:docker.io/valkey/valkey", name="Valkey", kind="image",
            source="charts/ambit/values.yaml:590", pinned="9.1.4", registry="docker.io",
            repository="valkey/valkey", tag="9.1.4", pinned_version=v.parse_version("9.1.4"),
            github="valkey-io/valkey",
        )
        v.enrich_part(part, valkey_sources(), TODAY)
        ids = {a["id"]: a for a in part.advisories}
        self.assertIn("GHSA-3cf8-frp8-89wv", ids)
        adv = ids["GHSA-3cf8-frp8-89wv"]
        self.assertIsNone(adv["fixed_version"])
        self.assertIsNone(adv["day0"])
        self.assertIsNone(adv["days_since_day0"])
        self.assertEqual(adv["waiting_on_upstream_since"], "2026-12-08")
        md = v.render_markdown([part], TODAY)
        self.assertIn("waiting on upstream since 2026-12-08", md)

    def test_published_before_pin_is_not_a_fix_since_pin(self):
        parts = {p.id: p for p in v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)}
        part = v.enrich_part(parts["image:docker.io/valkey/valkey"], valkey_sources(), TODAY)
        self.assertEqual(part.pinned_date, "2026-12-09")
        # The 2026-12-08 advisories predate the 9.1.5 release and list no fixed version;
        # older advisories are already fixed in 9.1.5.
        self.assertEqual(part.advisories, [])

    def test_textual_ranges_and_patched_versions(self):
        advs = {a["ghsa_id"]: a for a in load("valkey_advisories.json")}
        pin = v.parse_version("9.1.5")
        self.assertIsNone(v.advisory_from_github(advs["GHSA-9rfg-jx7v-52p6"], pin, "valkey"))
        self.assertIsNone(v.advisory_from_github(advs["GHSA-3885-pq5f-788j"], pin, "valkey"))

    def test_hydra_advisory_fixed_at_pin_is_excluded(self):
        sources = FixtureSources(
            releases={"ory/hydra": load("hydra_releases.json")},
            advisories={"ory/hydra": load("hydra_advisories.json")},
        )
        parts = {p.id: p for p in v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)}
        part = v.enrich_part(parts["image:docker.io/oryd/hydra"], sources, TODAY)
        self.assertEqual(part.advisories, [])
        self.assertEqual(part.same_line["version"], "26.2.0")
        self.assertEqual(part.newest["version"], "26.2.0")

    def test_osv_go_advisory_has_release_day0(self):
        sources = FixtureSources(
            go_html=text("go_releases.html"),
            osv={("Go", "stdlib", "1.26.0"): load("osv_go_1.26.0.json")},
        )
        part = v.Part(
            id="toolchain:go", name="Go toolchain", kind="toolchain", source="go.mod:3",
            pinned="1.26.0", pinned_version=v.parse_version("1.26.0"), release_source="go",
            osv_package=("Go", "stdlib"),
        )
        v.enrich_part(part, sources, datetime.date(2026, 3, 10))
        ids = {a["id"]: a for a in part.advisories}
        adv = ids["GO-2026-4599"]
        self.assertEqual(adv["source"], "osv")
        self.assertEqual(adv["fixed_version"], "1.26.1")
        self.assertEqual(adv["fixed_release"], "go1.26.1")
        self.assertEqual(adv["day0"], "2026-03-05")
        self.assertEqual(adv["days_since_day0"], 5)
        self.assertTrue(part.same_line["version"].startswith("1.26."))
        self.assertEqual(part.newest["version"], "1.27.5")

    def test_otel_dependency_advisory_is_not_compared_to_collector_version(self):
        # Recorded OTel advisories include one for github.com/prometheus/prometheus (<0.311.3);
        # its package version is not the collector version 0.167.0.
        raw = {
            "ghsa_id": "GHSA-test", "state": "published", "severity": "high", "published_at": "2026-06-08T00:00:00Z",
            "summary": "x", "html_url": "https://example.test",
            "vulnerabilities": [{"package": {"ecosystem": "go", "name": "github.com/prometheus/prometheus"},
                                 "vulnerable_version_range": "<0.311.3", "patched_versions": "0.311.3"}],
        }
        self.assertIsNone(v.advisory_from_github(raw, v.parse_version("0.167.0"), "opentelemetry-collector-contrib"))


class OutputTests(unittest.TestCase):
    def test_non_version_tag_and_markdown(self):
        parts = {p.id: p for p in v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)}
        sources = FixtureSources(tags={("envoyproxy/ratelimit", "63c7e9cc"): load("ratelimit_tag.json")})
        part = v.enrich_part(parts["image:docker.io/envoyproxy/ratelimit"], sources, TODAY)
        self.assertTrue(part.not_version_tag)
        self.assertIsNone(part.pinned_version)
        self.assertEqual(part.image_date, "2026-09-28")
        self.assertEqual(part.pinned_date, "2026-09-28")
        self.assertIsNone(part.same_line)
        self.assertIsNone(part.newest)
        md = v.render_markdown([part], TODAY)
        self.assertIn("not a version tag (image date 2026-09-28)", md)
        self.assertNotIn("applies", md.lower())
        self.assertNotIn("does not apply", md.lower())

    def test_json_fields_are_stable_and_documented(self):
        parts = {p.id: p for p in v.discover_parts(FIXED_ROOT, chart_files=CHART_FILES)}
        chart = v.enrich_part(parts["chart:toolhive-operator"], toolhive_sources(), TODAY)
        ratelimit = parts["image:docker.io/envoyproxy/ratelimit"]
        v.enrich_part(ratelimit, FixtureSources(tags={("envoyproxy/ratelimit", "63c7e9cc"): load("ratelimit_tag.json")}), TODAY)
        data = v.render_json([chart, ratelimit], TODAY, generated_at="2026-12-16T00:00:00Z")
        self.assertEqual(data["schema"], 1)
        self.assertEqual(data["today"], "2026-12-16")
        self.assertEqual(set(data), {"schema", "generated_at", "today", "day_zero", "parts"})
        p = data["parts"][0]
        self.assertEqual(set(p), {
            "id", "name", "kind", "source", "pinned", "pinned_version", "not_version_tag", "variant",
            "line", "pinned_date", "image_date", "upstream", "same_line", "newest", "advisories",
        })
        self.assertEqual(set(p["upstream"]), {"github", "registry", "repository"})
        self.assertEqual(set(p["same_line"]), {"version", "tag", "date", "url"})
        adv = p["advisories"][0]
        self.assertEqual(set(adv), {
            "id", "aliases", "source", "summary", "severity", "published", "url",
            "fixed_version", "fixed_release", "day0", "days_since_day0", "waiting_on_upstream_since",
        })
        self.assertIn(adv["severity"], ("critical", "high", "medium", "low", "unknown"))
        self.assertTrue(data["parts"][1]["not_version_tag"])
        self.assertEqual(data["parts"][1]["source"], "charts/ambit/values.yaml:588")


class LiveRepositoryTests(unittest.TestCase):
    def test_live_discovery_shape(self):
        # Reads the real files and checks only the shape: no pinned version or line number is written here.
        parts = v.discover_parts(ROOT, chart_files=CHART_FILES)
        kinds = {p.kind for p in parts}
        self.assertTrue({"image", "chart", "crds", "toolchain", "base-image"} <= kinds, kinds)
        for dep in ("agentgateway", "toolhive-operator"):
            self.assertIn(f"chart:{dep}", {p.id for p in parts})
        ids = {p.id for p in parts}
        self.assertEqual(len(parts), len(ids), "each part must appear once")
        reg = [p for p in parts if p.id == "image:ghcr.io/stacklok/thv-registry-api"]
        self.assertEqual(len(reg), 1, "the registry API image must appear once")
        self.assertTrue(reg[0].source.startswith("charts/ambit/values.yaml:"), reg[0].source)
        for crd in ("crds:gateway-api", "crds:agentgateway", "crds:toolhive"):
            self.assertIn(crd, ids)
        # No pinned image line of the live values.yaml is dropped.
        live = v.value_images((ROOT / "charts/ambit/values.yaml").read_text(), "charts/ambit/values.yaml", "0.0.1")
        self.assertEqual({int(p.source.rsplit(":", 1)[1]) for p in live}, detected_values_image_lines(ROOT))
        # Every part that points to a line of a repository file points to a line that holds its pinned value.
        checked = 0
        for p in parts:
            path, sep, line = p.source.rpartition(":")
            if not sep or not line.isdigit() or not (ROOT / path).is_file():
                continue
            lines = (ROOT / path).read_text().splitlines()
            self.assertLessEqual(int(line), len(lines), p.source)
            # The line holds the pinned value, or the name of the part: the console image has no tag in values.yaml
            # (its tag is the chart's appVersion), and a chart dependency points to its `name:` line.
            text_at = lines[int(line) - 1]
            names = [p.pinned, p.repository or "", p.id.split(":")[-1]]
            self.assertTrue(any(n and n in text_at for n in names), f"{p.id}: {p.source}")
            checked += 1
        self.assertGreaterEqual(checked, 10)


if __name__ == "__main__":
    unittest.main(verbosity=2)
