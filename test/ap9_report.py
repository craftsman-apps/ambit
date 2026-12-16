#!/usr/bin/env python3
"""Report writers, stop rules and measurement helpers of the AP9 load and reliability suites.

The shell scripts test/stress.sh, test/restarts.sh and test/rollback.sh collect raw measurements and call this
module to write the JSON files stress.json, restarts.json and rollback.json into OUT. Every JSON has the same
top-level fields:

  suite      "stress", "restarts" or "rollback"
  pass       true or false: the suite's own verdict (see each writer below)
  reason     one line that explains pass=false; "" when pass is true
  previous   null, or {"chart_version": "<previous release>"} for the rollback suite
  candidate  {"chart_version": ..., "commit": ..., "image": ...}
  settings   the effective values of every setting after the env overrides
  machine    {"hostname", "runner", "os", "kernel", "arch", "cpu_model", "cpu_cores", "memory_bytes",
              "kind_version", "kubernetes_version"}
  started    RFC 3339 UTC start time
  finished   RFC 3339 UTC end time

The suite-specific fields and the raw inputs of each writer are documented in the header of its script.
Only the Python standard library is used.
"""

import argparse
import datetime
import json
import os
import platform
import re
import subprocess
import sys

# Six Ambit components whose pods the stress suite watches.
COMPONENTS = ("gateway", "guard", "collector", "clickhouse", "console", "controller")


def utcnow():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def parse_time(s):
    if not isinstance(s, str) or not s:
        return None
    t = s.strip()
    if t.endswith("Z"):
        t = t[:-1] + "+00:00"
    try:
        d = datetime.datetime.fromisoformat(t)
    except ValueError:
        return None
    if d.tzinfo is None:
        d = d.replace(tzinfo=datetime.timezone.utc)
    return d


def run_text(cmd, timeout=20):
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
        if p.returncode != 0:
            return ""
        return p.stdout.strip()
    except Exception:
        return ""


def machine_info():
    sysname = platform.system()
    os_name = ""
    if sysname == "Darwin":
        name = run_text(["sw_vers", "-productName"])
        ver = run_text(["sw_vers", "-productVersion"])
        os_name = (name + " " + ver).strip()
    elif sysname == "Linux":
        try:
            for line in open("/etc/os-release", encoding="utf-8"):
                if line.startswith("PRETTY_NAME="):
                    os_name = line.split("=", 1)[1].strip().strip('"')
                    break
        except OSError:
            pass
    if not os_name:
        os_name = platform.platform()
    cpu_model = ""
    if sysname == "Darwin":
        cpu_model = run_text(["sysctl", "-n", "machdep.cpu.brand_string"])
    if not cpu_model and sysname == "Linux":
        try:
            for line in open("/proc/cpuinfo", encoding="utf-8"):
                if line.lower().startswith("model name"):
                    cpu_model = line.split(":", 1)[1].strip()
                    break
        except OSError:
            pass
    if not cpu_model:
        cpu_model = platform.processor() or platform.machine()
    memory = 0
    if sysname == "Darwin":
        v = run_text(["sysctl", "-n", "hw.memsize"])
        if v.isdigit():
            memory = int(v)
    elif sysname == "Linux":
        try:
            for line in open("/proc/meminfo", encoding="utf-8"):
                if line.startswith("MemTotal:"):
                    memory = int(line.split()[1]) * 1024
                    break
        except (OSError, ValueError, IndexError):
            pass
    kube = ""
    v = run_text(["kubectl", "version", "-o", "json"], timeout=30)
    if v:
        try:
            kube = json.loads(v).get("serverVersion", {}).get("gitVersion", "")
        except (ValueError, AttributeError):
            pass
    kind = run_text(["kind", "version"])
    if not kind:
        kind = run_text(["kind", "--version"])
    gh = os.environ.get("GITHUB_ACTIONS") == "true"
    return {
        "hostname": platform.node(),
        "runner": "GitHub-hosted" if gh else "local",
        "os": os_name,
        "kernel": platform.release(),
        "arch": platform.machine(),
        "cpu_model": cpu_model,
        "cpu_cores": os.cpu_count() or 0,
        "memory_bytes": memory,
        "kind_version": kind,
        "kubernetes_version": kube,
    }


def parse_setting(v):
    try:
        return json.loads(v)
    except ValueError:
        return v


def cmd_meta(args):
    settings = {}
    for item in args.setting:
        if "=" not in item:
            raise SystemExit(f"meta: --set wants key=value, got {item!r}")
        k, v = item.split("=", 1)
        settings[k] = parse_setting(v)
    try:
        previous = json.loads(args.previous)
    except ValueError as e:
        raise SystemExit(f"meta: --previous is not JSON: {e}")
    try:
        candidate = json.loads(args.candidate)
    except ValueError as e:
        raise SystemExit(f"meta: --candidate is not JSON: {e}")
    meta = {
        "suite": args.suite,
        "previous": previous,
        "candidate": candidate,
        "settings": settings,
        "machine": machine_info(),
        "started": args.started,
        "finished": args.finished,
    }
    text = json.dumps(meta, indent=2) + "\n"
    if args.out == "-":
        sys.stdout.write(text)
    else:
        with open(args.out, "w", encoding="utf-8") as f:
            f.write(text)


# --------------------------------------------------------------------------------------------------------------------
# Stress: the stop rule, the limiter and the JSON writer.

def stress_step_verdict(stats, max_error_pct=1.0, max_p99_ms=1000.0):
    """The stop rule of test/stress.sh: a step fails when the error rate is over max_error_pct or p99 is over max_p99_ms."""
    offered = int(stats.get("offered", 0))
    errors = int(stats.get("errors", 0))
    p99 = float(stats.get("p99_ms", 0.0))
    reasons = []
    if offered <= 0:
        reasons.append("no requests were measured")
        rate = 0.0
    else:
        rate = 100.0 * errors / offered
        if rate > max_error_pct:
            reasons.append(f"error rate {rate:.2f}% is over {max_error_pct:g}%")
    if p99 > max_p99_ms:
        reasons.append(f"p99 {p99:.1f} ms is over {max_p99_ms:g} ms")
    return (len(reasons) == 0, reasons)


def cmd_stress_verdict(args):
    with open(args.stats, encoding="utf-8") as f:
        stats = json.load(f)
    ok, reasons = stress_step_verdict(stats, args.max_error_pct, args.max_p99_ms)
    if ok:
        print("pass")
    else:
        print("fail: " + "; ".join(reasons))


def quantity_bytes(s):
    if s is None:
        return None
    s = str(s).strip()
    m = re.match(r"^([0-9.]+)([eE][+-]?[0-9]+)?([a-zA-Z]*)$", s)
    if not m:
        return None
    num = float(m.group(1) + (m.group(2) or ""))
    suf = m.group(3)
    mult = {"": 1, "Ki": 1024, "Mi": 1024 ** 2, "Gi": 1024 ** 3, "Ti": 1024 ** 4,
            "K": 1000, "M": 1000 ** 2, "G": 1000 ** 3, "T": 1000 ** 4, "k": 1000}.get(suf)
    if mult is None:
        return None
    return int(num * mult)


def quantity_millicores(s):
    if s is None:
        return None
    s = str(s).strip()
    m = re.match(r"^([0-9.]+)([eE][+-]?[0-9]+)?([a-zA-Z]*)$", s)
    if not m:
        return None
    num = float(m.group(1) + (m.group(2) or ""))
    suf = m.group(3)
    if suf == "m":
        return num
    if suf == "n":
        return num / 1e6
    if suf == "":
        return num * 1000.0
    return None


def parse_top_cpu(s):
    if s is None:
        return None
    s = str(s).strip()
    try:
        if s.endswith("m"):
            return float(s[:-1])
        if s.endswith("n"):
            return float(s[:-1]) / 1e6
        return float(s) * 1000.0
    except ValueError:
        return None


def parse_top_mem(s):
    if s is None:
        return None
    s = str(s).strip()
    m = re.match(r"^([0-9.]+)([a-zA-Z]*)$", s)
    if not m:
        return None
    num = float(m.group(1))
    suf = m.group(2)
    mult = {"": 1, "Ki": 1024, "Mi": 1024 ** 2, "Gi": 1024 ** 3, "Ti": 1024 ** 4,
            "K": 1000, "M": 1000 ** 2, "G": 1000 ** 3, "T": 1000 ** 4, "k": 1000}.get(suf)
    if mult is None:
        return None
    return int(num * mult)


def component_of(pod):
    meta = pod.get("metadata", {}) or {}
    labels = meta.get("labels", {}) or {}
    name = meta.get("name", "") or ""
    if labels.get("gateway.networking.k8s.io/gateway-name") == "ambit" or labels.get("gateway.networking.k8s.io/gateway-name"):
        return "gateway"
    app = labels.get("app.kubernetes.io/name", "")
    if app == "ambit-guard":
        return "guard"
    if app == "ambit-otel-collector":
        return "collector"
    if app == "ambit-clickhouse" or name.startswith("ambit-clickhouse"):
        return "clickhouse"
    if app == "ambit-console":
        return "console"
    if app == "ambit-controller":
        return "controller"
    return "other"


def pod_items(doc):
    if not doc:
        return {}
    items = doc.get("items") if isinstance(doc, dict) and "items" in doc else ([doc] if isinstance(doc, dict) else [])
    out = {}
    for p in items:
        name = (p.get("metadata") or {}).get("name")
        if name:
            out[name] = p
    return out


def pod_limits(pod):
    mem, cpu = 0, 0
    have_mem, have_cpu = True, True
    containers = (((pod or {}).get("spec") or {}).get("containers")) or []
    if not containers:
        return None, None
    for c in containers:
        limits = ((c.get("resources") or {}).get("limits")) or {}
        if "memory" in limits:
            v = quantity_bytes(limits["memory"])
            if v is None:
                have_mem = False
            else:
                mem += v
        else:
            have_mem = False
        if "cpu" in limits:
            v = quantity_millicores(limits["cpu"])
            if v is None:
                have_cpu = False
            else:
                cpu += v
        else:
            have_cpu = False
    return (mem if have_mem and mem > 0 else None, cpu if have_cpu and cpu > 0 else None)


def pod_restarts(pod):
    arr = ((pod or {}).get("status") or {}).get("containerStatuses") or []
    return sum(int(c.get("restartCount", 0) or 0) for c in arr)


def pod_oom_finished(pod):
    out = []
    arr = ((pod or {}).get("status") or {}).get("containerStatuses") or []
    for c in arr:
        t = ((c.get("lastState") or {}).get("terminated")) or {}
        if t.get("reason") == "OOMKilled" and t.get("finishedAt"):
            out.append(t.get("finishedAt"))
    return out


def cmd_pods_aggregate(args):
    started = parse_time(args.started_at)
    with open(args.pods_start, encoding="utf-8") as f:
        start = pod_items(json.load(f))
    with open(args.pods_end, encoding="utf-8") as f:
        end = pod_items(json.load(f))
    status = {}
    for name, p in end.items():
        status[name] = p
    for name, p in start.items():
        status.setdefault(name, p)

    samples = {}
    sample_count = 0
    if args.top and os.path.exists(args.top):
        for line in open(args.top, encoding="utf-8"):
            parts = line.split()
            if len(parts) < 4:
                continue
            try:
                int(parts[0])
            except ValueError:
                continue
            sample_count += 1
            pod, cpu, mem = parts[1], parse_top_cpu(parts[2]), parse_top_mem(parts[3])
            s = samples.setdefault(pod, {"cpu": None, "mem": None})
            if cpu is not None:
                s["cpu"] = cpu if s["cpu"] is None else max(s["cpu"], cpu)
            if mem is not None:
                s["mem"] = mem if s["mem"] is None else max(s["mem"], mem)

    components = {}
    names = sorted(set(status) | set(samples))
    for name in names:
        pod = status.get(name)
        comp = component_of(pod) if pod else "other"
        if comp == "other":
            continue
        c = components.setdefault(comp, {"pods": {}})
        s = samples.get(name, {"cpu": None, "mem": None})
        mem_lim, cpu_lim = pod_limits(pod)
        r0 = pod_restarts(start.get(name))
        r1 = pod_restarts(end.get(name))
        restarts_delta = r1 - r0 if name in start else r1
        if name not in end:
            restarts_delta = 0  # the pod was deleted, not restarted
        oom = 0
        for fin in pod_oom_finished(end.get(name)):
            ft = parse_time(fin)
            if started is None or ft is None or ft >= started:
                oom += 1
        c["pods"][name] = {
            "cpu_millicores_max": s["cpu"],
            "memory_bytes_max": s["mem"],
            "memory_limit_bytes": mem_lim,
            "cpu_limit_millicores": cpu_lim,
            "restarts_delta": restarts_delta,
            "oom_killed_delta": oom,
        }
    for comp, c in components.items():
        before = {n for n in start if component_of(start[n]) == comp}
        after = {n for n in end if component_of(end[n]) == comp}
        c["pods_replaced"] = sorted((before - after) | (after - before))

    doc = {
        "started_at": args.started_at,
        "ended_at": args.ended_at,
        "samples": sample_count,
        "components": components,
    }
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")


def choose_limiter(pods_doc):
    """Pick the pod that limited a step: an OOMKilled or restarted pod first, then the highest memory or CPU ratio at
    or above 80 % of the limit, then the highest CPU use, then the highest memory use."""
    candidates = []
    for comp, cdata in (pods_doc or {}).get("components", {}).items():
        for pod, p in (cdata.get("pods") or {}).items():
            candidates.append({
                "component": comp,
                "pod": pod,
                "cpu_millicores_max": p.get("cpu_millicores_max"),
                "memory_bytes_max": p.get("memory_bytes_max"),
                "memory_limit_bytes": p.get("memory_limit_bytes"),
                "cpu_limit_millicores": p.get("cpu_limit_millicores"),
                "restarts_delta": int(p.get("restarts_delta") or 0),
                "oom_killed_delta": int(p.get("oom_killed_delta") or 0),
            })
    if not candidates:
        return None

    def ratio(p, key, lim):
        v, l = p.get(key), p.get(lim)
        if v is None or not l:
            return None
        return float(v) / float(l)

    bad = [p for p in candidates if p["restarts_delta"] > 0 or p["oom_killed_delta"] > 0]
    if bad:
        p = max(bad, key=lambda x: (x["oom_killed_delta"] > 0, x["restarts_delta"],
                                    ratio(x, "memory_bytes_max", "memory_limit_bytes") or 0.0))
        reason = "oom_killed" if p["oom_killed_delta"] > 0 else "restarts"
        out = dict(p)
        out["reason"] = reason
        return out
    pressure = []
    for p in candidates:
        for kind, key, lim in (("memory", "memory_bytes_max", "memory_limit_bytes"),
                               ("cpu", "cpu_millicores_max", "cpu_limit_millicores")):
            r = ratio(p, key, lim)
            if r is not None:
                pressure.append((r, kind, p))
    if pressure:
        r, kind, p = max(pressure, key=lambda x: x[0])
        if r >= 0.8:
            out = dict(p)
            out["reason"] = kind
            return out
    cpu = [p for p in candidates if p.get("cpu_millicores_max") is not None]
    if cpu and max(p["cpu_millicores_max"] for p in cpu) > 0:
        p = max(cpu, key=lambda x: x["cpu_millicores_max"])
        out = dict(p)
        out["reason"] = "cpu"
        return out
    mem = [p for p in candidates if p.get("memory_bytes_max") is not None]
    if mem and max(p["memory_bytes_max"] for p in mem) > 0:
        p = max(mem, key=lambda x: x["memory_bytes_max"])
        out = dict(p)
        out["reason"] = "memory"
        return out
    out = dict(candidates[0])
    out["reason"] = "none"
    return out


def resolve_path(path, base):
    return path if os.path.isabs(path) else os.path.join(base, path)


def cmd_stress(args):
    with open(args.meta, encoding="utf-8") as f:
        meta = json.load(f)
    manifest_dir = os.path.dirname(os.path.abspath(args.manifest))
    paths = {}
    order = []
    with open(args.manifest, encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if not line.strip():
                continue
            cols = line.split("\t")
            if len(cols) < 5:
                raise SystemExit(f"stress manifest: want 5 tab-separated columns, got {line!r}")
            path, rate_s, stats_f, pods_f, dur_s = cols[:5]
            rate = float(rate_s)
            if rate.is_integer():
                rate = int(rate)
            with open(resolve_path(stats_f, manifest_dir), encoding="utf-8") as sf:
                stats = json.load(sf)
            pods_doc = None
            if pods_f and pods_f != "-" and os.path.exists(resolve_path(pods_f, manifest_dir)):
                with open(resolve_path(pods_f, manifest_dir), encoding="utf-8") as pf:
                    pods_doc = json.load(pf)
            offered = int(stats.get("offered", 0))
            errors = int(stats.get("errors", 0))
            p99 = float(stats.get("p99_ms", 0.0))
            ok, why = stress_step_verdict(stats, args.max_error_pct, args.max_p99_ms)
            step = {
                "rate": rate,
                "step_seconds": float(dur_s),
                "offered": offered,
                "completed": int(stats.get("completed", 0)),
                "errors": errors,
                "error_rate_pct": round(100.0 * errors / offered, 3) if offered else 0.0,
                "p50_ms": round(float(stats.get("p50_ms", 0.0)), 1),
                "p95_ms": round(float(stats.get("p95_ms", 0.0)), 1),
                "p99_ms": round(p99, 1),
                "statuses": stats.get("statuses", {}),
                "passed": ok,
                "fail_reasons": why,
                "limiting_pod": choose_limiter(pods_doc) if pods_doc else None,
                "pods": (pods_doc or {}).get("components", {}),
            }
            if path not in paths:
                paths[path] = []
                order.append(path)
            paths[path].append(step)

    out_paths = {}
    problems = []
    for path in order:
        steps = paths[path]
        last_passed = None
        first_failed = None
        failed_step = None
        for step in steps:
            if step["passed"]:
                last_passed = step["rate"]
            else:
                first_failed = step["rate"]
                failed_step = step
                break
        limiter = None
        if failed_step and failed_step.get("limiting_pod"):
            limiter = dict(failed_step["limiting_pod"])
            limiter["rate"] = failed_step["rate"]
        bp = {
            "last_passed_rate": last_passed,
            "first_failed_rate": first_failed,
            "limiting_pod": limiter,
        }
        out_paths[path] = {
            "steps": steps,
            "last_passed_rate": last_passed,
            "first_failed_rate": first_failed,
            "breaking_point": bp,
        }
        if first_failed is None:
            problems.append(f"{path} passed every step up to rate {steps[-1]['rate'] if steps else 'none'}")
    ok = len(problems) == 0 and len(order) > 0
    if not order:
        problems.append("no steps were recorded")
    doc = dict(meta)
    doc["suite"] = "stress"
    doc["pass"] = ok
    doc["reason"] = "" if ok else "; ".join(problems)
    doc["rule"] = {
        "max_error_rate_pct": args.max_error_pct,
        "max_p99_ms": args.max_p99_ms,
        "fail_if": f"errors/offered > {args.max_error_pct:g}% or p99 > {args.max_p99_ms:g} ms for a step",
        "limiter_rule": "first an OOMKilled or restarted watched pod, then a pod at 80% or more of a memory or CPU limit, then the highest CPU use, then the highest memory use",
    }
    doc["paths"] = out_paths
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")


# --------------------------------------------------------------------------------------------------------------------
# Restarts under load.

CONSOLE_SHUTDOWN_NOTE = (
    "The console writes its own audit records (MCP app request and approval records, console test presses). "
    "When the console pod stops it waits up to 10 s for running requests, then closes its recorder; a record queued "
    "after that is dropped (issue #394), counted in ambit_console_audit_send_failures_total{reason=\"closed\"} and "
    "alerted by AmbitConsoleAuditSendFailed. This suite counts the gateway call records of the load run ID; the "
    "console stop does not write or hold gateway call records, so gateway call records lost because of it are 0, and "
    "the console records described in #394 are not part of that count."
)


def read_tsv(path):
    rows = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if not line.strip():
                continue
            rows.append(line.split("\t"))
    return rows


def cmd_restarts(args):
    with open(args.meta, encoding="utf-8") as f:
        meta = json.load(f)
    manifest_dir = os.path.dirname(os.path.abspath(args.manifest))
    windows = {}
    order = []
    for cols in read_tsv(args.manifest):
        if len(cols) < 7:
            raise SystemExit(f"restarts manifest: want 7 columns, got {cols!r}")
        wid, kind, method, target, run_id, stop_started, ready_after = cols[:7]
        pod = cols[7] if len(cols) > 7 else ""
        if wid not in windows:
            windows[wid] = {
                "id": wid,
                "kind": kind,
                "method": method,
                "target": target,
                "pod": pod,
                "run_id": run_id,
                "run_id_hash": None,
                "stop_started": stop_started or None,
                "ready_after_seconds": round(float(ready_after), 2) if ready_after not in ("", None) else None,
                "phases": {},
                "calls_sent": 0,
                "completed": 0,
                "errors": 0,
                "statuses": {},
                "by_path": {},
            }
            order.append(wid)
    for cols in read_tsv(args.stats):
        if len(cols) < 4:
            raise SystemExit(f"restarts stats: want 4 columns, got {cols!r}")
        wid, phase, path, stats_f = cols[:4]
        if wid not in windows:
            raise SystemExit(f"restarts stats for unknown window {wid!r}")
        with open(resolve_path(stats_f, manifest_dir), encoding="utf-8") as f:
            st = json.load(f)
        w = windows[wid]
        w["phases"].setdefault(phase, {"calls_sent": 0, "statuses": {}})
        offered = int(st.get("offered", 0))
        w["calls_sent"] += offered
        w["completed"] += int(st.get("completed", 0))
        w["errors"] += int(st.get("errors", 0))
        for k, v in (st.get("statuses") or {}).items():
            w["statuses"][str(k)] = w["statuses"].get(str(k), 0) + int(v)
        w["phases"][phase]["calls_sent"] += offered
        for k, v in (st.get("statuses") or {}).items():
            w["phases"][phase]["statuses"][str(k)] = w["phases"][phase]["statuses"].get(str(k), 0) + int(v)
        bp = w["by_path"].setdefault(path, {"calls_sent": 0, "completed": 0, "errors": 0, "statuses": {}})
        bp["calls_sent"] += offered
        bp["completed"] += int(st.get("completed", 0))
        bp["errors"] += int(st.get("errors", 0))
        for k, v in (st.get("statuses") or {}).items():
            bp["statuses"][str(k)] = bp["statuses"].get(str(k), 0) + int(v)
    stored = {}
    for cols in read_tsv(args.counts):
        if len(cols) < 2:
            raise SystemExit(f"restarts counts: want 2 columns, got {cols!r}")
        stored[cols[0]] = int(cols[1])
    hashes = {}
    if args.hashes and os.path.exists(args.hashes):
        for cols in read_tsv(args.hashes):
            if len(cols) >= 2:
                hashes[cols[0]] = cols[1]

    out_windows = []
    totals = {"calls_sent": 0, "completed": 0, "errors": 0, "statuses": {}, "records_stored": 0,
              "lost_records": 0, "extra_records": 0}
    quiet = None
    problems = []
    for wid in order:
        w = windows[wid]
        stored_n = stored.get(wid, 0)
        answered = sum(v for k, v in w["statuses"].items() if k != "0")
        not_answered = int(w["statuses"].get("0", 0))
        lost = max(0, w["calls_sent"] - stored_n)
        extra = max(0, stored_n - w["calls_sent"])
        lost_ans = max(0, answered - stored_n)
        out = {
            "id": w["id"],
            "kind": w["kind"],
            "method": w["method"],
            "target": w["target"],
            "pod": w.get("pod", ""),
            "run_id": w["run_id"],
            "run_id_hash": hashes.get(wid),
            "stop_started": w["stop_started"],
            "ready_after_seconds": w["ready_after_seconds"],
            "calls_sent": w["calls_sent"],
            "completed": w["completed"],
            "errors": w["errors"],
            "answered": answered,
            "not_answered": not_answered,
            "statuses": dict(sorted(w["statuses"].items(), key=lambda kv: int(kv[0]) if kv[0].isdigit() else 999)),
            "records_stored": stored_n,
            "lost_records": lost,
            "extra_records": extra,
            "lost_answered_records": lost_ans,
            "by_path": w["by_path"],
            "phases": w["phases"],
        }
        if w["kind"] == "quiet":
            out["passed"] = (w["calls_sent"] > 0 and lost == 0 and extra == 0)
            quiet = out
            if w["calls_sent"] <= 0:
                problems.append("quiet run sent no requests")
            if lost != 0:
                problems.append(f"quiet run lost {lost} of {w['calls_sent']} audit records")
            if extra != 0:
                problems.append(f"quiet run stored {extra} more records than calls sent")
        else:
            out_windows.append(out)
            if w["ready_after_seconds"] is None:
                problems.append(f"stop {w['id']} did not record when the pod became ready")
            totals["calls_sent"] += w["calls_sent"]
            totals["completed"] += w["completed"]
            totals["errors"] += w["errors"]
            for k, v in w["statuses"].items():
                totals["statuses"][k] = totals["statuses"].get(k, 0) + v
            totals["records_stored"] += stored_n
            totals["lost_records"] += lost
            totals["extra_records"] += extra
    if quiet is None:
        problems.append("no quiet run was recorded")
    ok = len(problems) == 0
    doc = dict(meta)
    doc["suite"] = "restarts"
    doc["pass"] = ok
    doc["reason"] = "" if ok else "; ".join(problems)
    doc["quiet"] = quiet
    doc["stops"] = out_windows
    doc["totals"] = totals
    doc["explanations"] = {"console_shutdown_issue_394": CONSOLE_SHUTDOWN_NOTE}
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")


# --------------------------------------------------------------------------------------------------------------------
# Rollback to the previous release.

def cmd_rollback(args):
    with open(args.meta, encoding="utf-8") as f:
        meta = json.load(f)
    checks = []
    phases = {}
    for cols in read_tsv(args.checks):
        if len(cols) < 4:
            raise SystemExit(f"rollback checks: want 4 columns, got {cols!r}")
        phase, check, ok_s, detail = cols[0], cols[1], cols[2], "\t".join(cols[3:])
        ok = ok_s == "true"
        checks.append({"phase": phase, "check": check, "passed": ok, "detail": detail})
        phases.setdefault(phase, {"passed": True, "failed_checks": []})
        if not ok:
            phases[phase]["passed"] = False
            phases[phase]["failed_checks"].append(check)
    problems = []
    for phase, p in phases.items():
        if not p["passed"]:
            problems.append(f"{phase}: " + ", ".join(p["failed_checks"]))
    for needed in ("before_upgrade", "after_upgrade", "after_rollback"):
        if needed not in phases:
            problems.append(f"phase {needed} did not run")
    ok = len(problems) == 0
    doc = dict(meta)
    doc["suite"] = "rollback"
    doc["pass"] = ok
    doc["reason"] = "" if ok else "; ".join(problems)
    doc["phases"] = phases
    doc["checks"] = checks
    if args.extra:
        with open(args.extra, encoding="utf-8") as f:
            extra = json.load(f)
        doc.update(extra)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")



# --------------------------------------------------------------------------------------------------------------------
# Controller-owned fields (the access-log policy and the other objects the controller applies server-side).

CONTROLLER_FIELD_MANAGER = "ambit-controller"
CONTROLLER_SNAPSHOT_KINDS = (
    "agentgatewaypolicies.agentgateway.dev",
    "agentgatewaybackends.agentgateway.dev",
    "agentgatewaymodels.agentgateway.dev",
    "agentgatewayparameters.agentgateway.dev",
    "gateways.gateway.networking.k8s.io",
    "mcpservers.toolhive.stacklok.dev",
    "networkpolicies",
    "configmaps",
)


def managed_field_paths(fields, prefix=""):
    out = []
    if not isinstance(fields, dict):
        return out
    for k, v in fields.items():
        if k == ".":
            if isinstance(v, dict) and not v and prefix:
                out.append(prefix)
            continue
        if k.startswith("f:"):
            name = k[2:]
            p = prefix + "." + name if prefix else name
            sub = managed_field_paths(v, p) if isinstance(v, dict) else []
            if sub:
                out.extend(sub)
            else:
                out.append(p)
        elif k.startswith("k:"):
            if isinstance(v, dict):
                sub = managed_field_paths(v, prefix + "[]")
                out.extend(sub)
    return out


def controller_fields_snapshot(ns):
    entries = []
    for res in CONTROLLER_SNAPSHOT_KINDS:
        p = subprocess.run(["kubectl", "-n", ns, "get", res, "--show-managed-fields", "-o", "json"], capture_output=True, text=True, timeout=30)
        if p.returncode != 0 or not p.stdout.strip():
            continue
        try:
            doc = json.loads(p.stdout)
        except ValueError:
            continue
        for item in doc.get("items", []):
            meta = item.get("metadata") or {}
            kind = item.get("kind") or ""
            name = meta.get("name", "")
            for mf in meta.get("managedFields") or []:
                manager = mf.get("manager", "")
                if manager == CONTROLLER_FIELD_MANAGER:
                    entries.append({
                        "kind": kind,
                        "name": name,
                        "manager": manager,
                        "subresource": mf.get("subResource") or "",
                        "fields": sorted(set(managed_field_paths(mf.get("fieldsV1") or {}))),
                    })
    entries.sort(key=lambda e: (e["kind"], e["name"], e["manager"], e["subresource"]))
    return {"snapshot": entries}


def controller_fields_check(before, after):
    def key(e):
        return (e["kind"], e["name"], e["manager"], e["subresource"])

    after_map = {}
    for e in after.get("snapshot", []):
        after_map[key(e)] = set(e.get("fields", []))
    missing = []
    objects = set()
    recorded_fields = 0
    before_entries = before.get("snapshot", [])
    for e in before_entries:
        objects.add((e["kind"], e["name"]))
        recorded_fields += len(e.get("fields", []))
        have = after_map.get(key(e))
        label = "%s/%s" % (e["kind"], e["name"])
        if e.get("subresource"):
            label += " (%s)" % e["subresource"]
        if have is None:
            missing.append("%s: fields owned by %s are gone" % (label, e["manager"]))
            continue
        lost = sorted(set(e.get("fields", [])) - have)
        if lost:
            missing.append("%s: %d field path(s) no longer owned by %s: %s" % (label, len(lost), e["manager"], ", ".join(lost[:4])))
    if not before_entries:
        missing.append("no fields owned by %s were recorded" % CONTROLLER_FIELD_MANAGER)
    return {
        "restored": len(missing) == 0,
        "recorded_objects": len(objects),
        "recorded_fields": recorded_fields,
        "missing": missing,
    }


def cmd_controller_fields(args):
    snap = controller_fields_snapshot(args.ns)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(snap, f, indent=2)
        f.write("\n")


def cmd_controller_fields_check(args):
    with open(args.before, encoding="utf-8") as f:
        before = json.load(f)
    with open(args.after, encoding="utf-8") as f:
        after = json.load(f)
    res = controller_fields_check(before, after)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(res, f, indent=2)
        f.write("\n")


def main():
    ap = argparse.ArgumentParser(description="AP9 report writers and helpers")
    sub = ap.add_subparsers(dest="cmd", required=True)

    pm = sub.add_parser("meta", help="write the common top-level metadata (machine, settings, versions, times)")
    pm.add_argument("--suite", required=True, choices=["stress", "restarts", "rollback"])
    pm.add_argument("--started", required=True)
    pm.add_argument("--finished", required=True)
    pm.add_argument("--previous", default="null", help="JSON value of previous")
    pm.add_argument("--candidate", default="null", help="JSON value of candidate")
    pm.add_argument("--set", dest="setting", action="append", default=[], help="setting key=value (repeatable)")
    pm.add_argument("--out", required=True)
    pm.set_defaults(func=cmd_meta)

    pv = sub.add_parser("stress-verdict", help="print pass or fail:<reasons> for one recorded step")
    pv.add_argument("--stats", required=True)
    pv.add_argument("--max-error-pct", type=float, default=1.0)
    pv.add_argument("--max-p99-ms", type=float, default=1000.0)
    pv.set_defaults(func=cmd_stress_verdict)

    pp = sub.add_parser("pods-aggregate", help="aggregate kubectl top samples and pod snapshots of one step")
    pp.add_argument("--top", default="")
    pp.add_argument("--pods-start", required=True)
    pp.add_argument("--pods-end", required=True)
    pp.add_argument("--started-at", required=True)
    pp.add_argument("--ended-at", required=True)
    pp.add_argument("--out", required=True)
    pp.set_defaults(func=cmd_pods_aggregate)

    ps = sub.add_parser("stress", help="write stress.json from the step manifest")
    ps.add_argument("--manifest", required=True)
    ps.add_argument("--meta", required=True)
    ps.add_argument("--max-error-pct", type=float, default=1.0)
    ps.add_argument("--max-p99-ms", type=float, default=1000.0)
    ps.add_argument("--out", required=True)
    ps.set_defaults(func=cmd_stress)

    pr = sub.add_parser("restarts", help="write restarts.json from the recorded windows")
    pr.add_argument("--manifest", required=True)
    pr.add_argument("--stats", required=True)
    pr.add_argument("--counts", required=True)
    pr.add_argument("--hashes", default="")
    pr.add_argument("--meta", required=True)
    pr.add_argument("--out", required=True)
    pr.set_defaults(func=cmd_restarts)

    pb = sub.add_parser("rollback", help="write rollback.json from the recorded checks")
    pb.add_argument("--checks", required=True)
    pb.add_argument("--meta", required=True)
    pb.add_argument("--extra", default="")
    pb.add_argument("--out", required=True)
    pb.set_defaults(func=cmd_rollback)

    pcf = sub.add_parser("controller-fields", help="snapshot the fields owned by the ambit-controller field manager")
    pcf.add_argument("--ns", required=True)
    pcf.add_argument("--out", required=True)
    pcf.set_defaults(func=cmd_controller_fields)

    pcc = sub.add_parser("controller-fields-check", help="check that the controller still owns the recorded fields")
    pcc.add_argument("--before", required=True)
    pcc.add_argument("--after", required=True)
    pcc.add_argument("--out", required=True)
    pcc.set_defaults(func=cmd_controller_fields_check)

    args = ap.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
