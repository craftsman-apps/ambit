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
import hashlib
import json
import os
import platform
import re
import subprocess
import sys
import tempfile

# Six Ambit components whose pods the stress suite watches.
COMPONENTS = ("gateway", "guard", "collector", "clickhouse", "console", "controller")


def utcnow():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def write_json(path, doc):
    """Write a JSON document atomically: a temporary file in the same directory is renamed over path, so a reader
    never sees a half-written file and a failed run leaves no old JSON with the same name."""
    d = os.path.dirname(os.path.abspath(path))
    os.makedirs(d, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".tmp-", suffix=".json", dir=d)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(doc, f, indent=2)
            f.write("\n")
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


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
    if args.out == "-":
        sys.stdout.write(json.dumps(meta, indent=2) + "\n")
    else:
        write_json(args.out, meta)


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
    sender = stats.get("sender")
    if isinstance(sender, dict) and sender.get("sustained") is False:
        reasons.append("sender could not sustain the requested rate (planned=%s offered=%s max_lag=%.1f ms)" % (
            sender.get("planned"), sender.get("offered"), float(sender.get("max_lag_ms", 0.0))))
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
    write_json(args.out, doc)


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
                "sender": stats.get("sender"),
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
        "fail_if": f"errors/offered > {args.max_error_pct:g}% or p99 > {args.max_p99_ms:g} ms for a step, or the sender did not sustain the requested rate",
        "limiter_rule": "first an OOMKilled or restarted watched pod, then a pod at 80% or more of a memory or CPU limit, then the highest CPU use, then the highest memory use",
    }
    doc["paths"] = out_paths
    write_json(args.out, doc)


# --------------------------------------------------------------------------------------------------------------------
# Restarts under load.

CONSOLE_SHUTDOWN_NOTE = (
    "Console audit record loss during a console stop is NOT MEASURED by this suite: its load sends gateway model "
    "and MCP calls only, tagged with a run-ID session header. The known behaviour of issue #394 is separate: the "
    "console writes its own audit records (MCP app request and approval records, console test presses), waits up to "
    "10 s for running requests when it stops, then closes its recorder, and a record queued after that is dropped, "
    "counted in ambit_console_audit_send_failures_total{reason=\"closed\"} and alerted by "
    "AmbitConsoleAuditSendFailed. The console stop's lost records here count gateway call records only; the console "
    "does not write or hold them."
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
            raise SystemExit(f"restarts manifest: want at least 7 columns, got {cols!r}")
        wid, kind, method, target, run_id, stop_started, ready_after = cols[:7]
        pod = cols[7] if len(cols) > 7 else ""
        win_start = cols[8] if len(cols) > 8 else ""
        win_end = cols[9] if len(cols) > 9 else ""
        error = cols[10] if len(cols) > 10 else ""
        if wid not in windows:
            windows[wid] = {
                "id": wid,
                "kind": kind,
                "method": method,
                "target": target,
                "pod": pod,
                "run_id": run_id,
                "run_id_hash": None,
                "window_started": win_start or None,
                "window_ended": win_end or None,
                "error": error or None,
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
            raise SystemExit(f"restarts stats: want at least 4 columns, got {cols!r}")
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
    counts = {}
    for cols in read_tsv(args.counts):
        if len(cols) < 5:
            raise SystemExit(f"restarts counts: want 5 columns (window, rows, distinct, confirmed, query_errors), got {cols!r}")
        rows_s, distinct_s, conf_s, err_s = cols[1], cols[2], cols[3], cols[4]
        counts[cols[0]] = {
            "rows": int(rows_s) if rows_s.isdigit() else None,
            "distinct": int(distinct_s) if distinct_s.isdigit() else None,
            "confirmed": conf_s == "true",
            "query_errors": int(err_s) if err_s.isdigit() else 0,
        }
    hashes = {}
    if args.hashes and os.path.exists(args.hashes):
        for cols in read_tsv(args.hashes):
            if len(cols) >= 2:
                hashes[cols[0]] = cols[1]

    out_windows = []
    totals = {"calls_sent": 0, "completed": 0, "errors": 0, "statuses": {}, "records_stored": 0,
              "records_distinct": 0, "missing_records": 0, "duplicate_records": 0, "lost_records": 0,
              "extra_records": 0, "unconfirmed_windows": []}
    quiet = None
    problems = []
    for wid in order:
        w = windows[wid]
        c = counts.get(wid, {"rows": None, "distinct": None, "confirmed": False, "query_errors": 0})
        rows, distinct = c["rows"], c["distinct"]
        confirmed = c["confirmed"]
        answered = sum(v for k, v in w["statuses"].items() if k != "0")
        not_answered = int(w["statuses"].get("0", 0))
        if confirmed and rows is not None and distinct is not None:
            duplicate = max(0, rows - distinct)
            missing = max(0, w["calls_sent"] - distinct)
            extra_distinct = max(0, distinct - w["calls_sent"])
            lost_ans = max(0, answered - distinct)
        else:
            duplicate = missing = extra_distinct = lost_ans = None
        out = {
            "id": w["id"],
            "kind": w["kind"],
            "method": w["method"],
            "target": w["target"],
            "pod": w.get("pod", ""),
            "run_id": w["run_id"],
            "run_id_hash": hashes.get(wid),
            "window_started": w["window_started"],
            "window_ended": w["window_ended"],
            "error": w["error"],
            "stop_started": w["stop_started"],
            "ready_after_seconds": w["ready_after_seconds"],
            "calls_sent": w["calls_sent"],
            "completed": w["completed"],
            "errors": w["errors"],
            "answered": answered,
            "not_answered": not_answered,
            "statuses": dict(sorted(w["statuses"].items(), key=lambda kv: int(kv[0]) if kv[0].isdigit() else 999)),
            "records_stored": rows,
            "records_distinct": distinct,
            "duplicate_records": duplicate,
            "missing_records": missing,
            "extra_distinct_records": extra_distinct,
            "lost_records": missing,
            "extra_records": extra_distinct,
            "lost_answered_records": lost_ans,
            "count_confirmed": confirmed,
            "query_errors": c["query_errors"],
            "incomplete_count": not confirmed,
            "by_path": w["by_path"],
            "phases": w["phases"],
        }
        if not confirmed:
            problems.append(f"{w['id']}: audit record count was not confirmed (query_errors={c['query_errors']}, rows={rows}, distinct={distinct})")
        if w["kind"] == "quiet":
            out["passed"] = (w["calls_sent"] > 0 and confirmed and missing == 0 and duplicate == 0 and extra_distinct == 0)
            quiet = out
            if w["calls_sent"] <= 0:
                problems.append("quiet run sent no requests")
            elif confirmed:
                if missing:
                    problems.append(f"quiet run is missing {missing} of {w['calls_sent']} audit records")
                if duplicate:
                    problems.append(f"quiet run has {duplicate} duplicate audit records")
                if extra_distinct:
                    problems.append(f"quiet run has {extra_distinct} more distinct records than calls sent")
        else:
            out_windows.append(out)
            if w["error"]:
                problems.append(f"stop {w['id']}: {w['error']}")
            elif w["ready_after_seconds"] is None:
                problems.append(f"stop {w['id']} did not record when the pod became ready")
            totals["calls_sent"] += w["calls_sent"]
            totals["completed"] += w["completed"]
            totals["errors"] += w["errors"]
            for k, v in w["statuses"].items():
                totals["statuses"][k] = totals["statuses"].get(k, 0) + v
            if confirmed and rows is not None and distinct is not None:
                totals["records_stored"] += rows
                totals["records_distinct"] += distinct
                totals["missing_records"] += missing
                totals["duplicate_records"] += duplicate
                totals["lost_records"] += missing
                totals["extra_records"] += extra_distinct
            else:
                totals["unconfirmed_windows"].append(w["id"])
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
    doc["console_audit_loss_measured"] = False
    doc["match"] = "records in the window time range with a non-empty ambit.session.client hash; distinct hashes are calls recorded once, rows minus distinct are duplicates"
    doc["explanations"] = {"console_shutdown_issue_394": CONSOLE_SHUTDOWN_NOTE}
    write_json(args.out, doc)


# --------------------------------------------------------------------------------------------------------------------
# Rollback to the previous release.

ROLLBACK_REQUIRED_CHECKS = {
    "before_upgrade": ("state_created", "model_call", "mcp_tool_call", "audit_records_arrive",
                       "approved_tools_unchanged", "budget_ready", "agent_key_works", "installed_versions",
                       "console_image"),
    "after_upgrade": ("upgrade_command", "model_call", "mcp_tool_call", "audit_records_arrive",
                      "approved_tools_unchanged", "budget_ready", "agent_key_works", "installed_versions",
                      "console_image"),
    "after_rollback": ("rollback_ambit", "rollback_ambit_crds", "model_call", "mcp_tool_call", "audit_records_arrive",
                       "audit_records_survive", "controller_fields_restored",
                       "dependency_crds_compatible_with_previous", "audit_store_readable",
                       "approved_tools_unchanged", "budget_ready", "agent_key_works", "installed_versions",
                       "console_image"),
}
ONE_WAY_CHECKS = {"dependency_crds_compatible_with_previous", "audit_store_readable"}


def cmd_rollback(args):
    with open(args.meta, encoding="utf-8") as f:
        meta = json.load(f)
    checks = []
    phases = {}
    seen = {}
    for cols in read_tsv(args.checks):
        if len(cols) < 4:
            raise SystemExit(f"rollback checks: want 4 columns, got {cols!r}")
        phase, check, ok_s, detail = cols[0], cols[1], cols[2], "\t".join(cols[3:])
        ok = ok_s == "true"
        checks.append({"phase": phase, "check": check, "passed": ok, "detail": detail})
        seen.setdefault(phase, set()).add(check)
        phases.setdefault(phase, {"passed": True, "failed_checks": []})
        if not ok:
            phases[phase]["passed"] = False
            phases[phase]["failed_checks"].append(check)
    problems = []
    for phase in ROLLBACK_REQUIRED_CHECKS:
        if phase not in phases:
            problems.append(f"phase {phase} did not run")
            continue
        missing = [c for c in ROLLBACK_REQUIRED_CHECKS[phase] if c not in seen.get(phase, set())]
        if missing:
            problems.append(f"{phase}: missing check(s) " + ", ".join(missing))
    for phase, p in phases.items():
        if not p["passed"]:
            problems.append(f"{phase}: " + ", ".join(p["failed_checks"]))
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
    specific = [c for c in checks if not c["passed"] and c["check"] in ONE_WAY_CHECKS]
    one_way = None
    if specific:
        one_way = "; ".join(f"{c['phase']} {c['check']}: {c['detail']}" for c in specific)
    if isinstance(doc.get("rollback"), dict):
        doc["rollback"]["one_way_change"] = one_way
    write_json(args.out, doc)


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
            # A keyed list entry (for example one rule or one selector): keep its key in the path, so two entries
            # with different selectors or keys never collapse into one path.
            p = prefix + "[" + k[2:] + "]"
            sub = managed_field_paths(v, p) if isinstance(v, dict) else []
            if sub:
                out.extend(sub)
            else:
                out.append(p)
    return out


CONTROLLER_REQUIRED_OBJECTS = ("AgentgatewayPolicy/ambit-access-log",)


def controller_fields_snapshot(ns):
    entries = []
    errors = []
    for res in CONTROLLER_SNAPSHOT_KINDS:
        p = subprocess.run(["kubectl", "-n", ns, "get", res, "--show-managed-fields", "-o", "json"], capture_output=True, text=True, timeout=30)
        if p.returncode != 0:
            err = (p.stderr or "").strip().splitlines()[-1] if (p.stderr or "").strip() else "kubectl get %s failed" % res
            # Optional kinds that this cluster does not have are not capture errors; other errors are.
            if "doesn't have a resource type" not in err and "not found" not in err.lower():
                errors.append("%s: %s" % (res, err[:200]))
            continue
        if not p.stdout.strip():
            continue
        try:
            doc = json.loads(p.stdout)
        except ValueError as e:
            errors.append("%s: invalid JSON: %s" % (res, e))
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
    present = {"%s/%s" % (e["kind"], e["name"]) for e in entries}
    missing_required = [r for r in CONTROLLER_REQUIRED_OBJECTS if r not in present]
    return {"snapshot": entries, "errors": errors, "missing_required": missing_required}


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
    before_objects = {"%s/%s" % (e["kind"], e["name"]) for e in before_entries}
    after_objects = {"%s/%s" % (e["kind"], e["name"]) for e in after.get("snapshot", [])}
    for req in CONTROLLER_REQUIRED_OBJECTS:
        if req not in before_objects:
            missing.append("required object %s was not recorded in the reference snapshot" % req)
        if req not in after_objects:
            missing.append("required object %s is missing after rollback" % req)
    for label, doc in (("reference", before), ("after", after)):
        for err in doc.get("errors") or []:
            missing.append("%s snapshot error: %s" % (label, err))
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
    write_json(args.out, snap)


def cmd_controller_fields_check(args):
    with open(args.before, encoding="utf-8") as f:
        before = json.load(f)
    with open(args.after, encoding="utf-8") as f:
        after = json.load(f)
    res = controller_fields_check(before, after)
    write_json(args.out, res)




# --------------------------------------------------------------------------------------------------------------------
# Parsing of MCP responses and Helm rollback conflict logs.

def mcp_response_ok(text):
    """True when text (plain JSON or SSE data lines) is a JSON-RPC response with a result and no error, and a tool
    result whose isError is not true. Returns (ok, detail)."""
    candidates = []
    t = (text or "").strip()
    if not t:
        return False, "empty MCP response"
    try:
        candidates.append(json.loads(t))
    except ValueError:
        for line in text.splitlines():
            line = line.strip()
            if line.startswith("data:"):
                payload = line[5:].strip()
                if not payload or payload == "[DONE]":
                    continue
                try:
                    candidates.append(json.loads(payload))
                except ValueError:
                    pass
    if not candidates:
        return False, "not JSON or SSE data"
    last_reason = "no JSON-RPC result"
    for obj in candidates:
        if not isinstance(obj, dict):
            continue
        if "error" in obj:
            e = obj["error"]
            msg = e.get("message") if isinstance(e, dict) else e
            return False, "JSON-RPC error: %s" % str(msg)[:200]
        if "result" in obj:
            r = obj["result"]
            if isinstance(r, dict) and r.get("isError") is True:
                content = r.get("content") or []
                txt = ""
                if content and isinstance(content[0], dict):
                    txt = str(content[0].get("text", ""))
                return False, "tool result isError: %s" % txt[:200]
            return True, "result"
    return False, last_reason


def cmd_mcp_check(args):
    try:
        text = open(args.file, encoding="utf-8", errors="replace").read()
    except OSError as e:
        print("cannot read %s: %s" % (args.file, e))
        sys.exit(1)
    ok, detail = mcp_response_ok(text)
    print(detail)
    sys.exit(0 if ok else 1)


RELEASE_FIELD_MANAGERS = {"helm", "ambit", "ambit-cli"}
CONTROLLER_POLICY_NAMES = ("ambit-access-log", "ambit-public-access-log")


def parse_helm_conflicts(text):
    """Classify the conflicts in a Helm 4 rollback log: release-owned conflicts (managers helm, ambit, ambit-cli)
    can be retried with --force-conflicts; conflicts with the controller on the access-log policies follow the
    documented controller steps (stop the controller, delete the policy); anything else must not be forced."""
    if "\nError:" in text:
        body = text.split("\nError:", 1)[1]
    elif text.startswith("Error:"):
        body = text.split("Error:", 1)[1]
    else:
        body = text
    body = body.replace("\\n", "\n").replace('\\"', '"')
    body = body.replace(" && conflict occurred while applying object ", "\nconflict occurred while applying object ")
    conflicts = []
    seen = set()
    for block in body.split("conflict occurred while applying object ")[1:]:
        m = re.match(r"(\S+)", block)
        if not m:
            continue
        obj = m.group(1)
        managers = re.findall(r'conflicts? with "([^"]+)" using', block)
        if not managers:
            managers = re.findall(r'conflicts? with "([^"]+)"', block)
        if not managers:
            managers = ["unknown"]
        fields = []
        for line in block.splitlines():
            if line.startswith("- ."):
                fields.append(line[2:].strip())
        for x in re.findall(r"using [^:\n]+: (\.\S.*)$", block, re.M):
            x = x.split("conflict occurred", 1)[0].strip()
            if x and x not in fields:
                fields.append(x)
        for mgr in sorted(set(managers)):
            key = (obj, mgr, tuple(sorted(set(fields))))
            if key in seen:
                continue
            seen.add(key)
            conflicts.append({"object": obj, "manager": mgr, "fields": sorted(set(fields))})
    release = []
    controller = []
    unhandled = []
    for c in conflicts:
        base = c["object"].rsplit("/", 1)[-1]
        if c["manager"] in RELEASE_FIELD_MANAGERS:
            release.append(c)
        elif c["manager"] == CONTROLLER_FIELD_MANAGER and base in CONTROLLER_POLICY_NAMES:
            controller.append(base)
        else:
            unhandled.append(c)
    return {
        "field_conflicts": bool(conflicts),
        "conflicts": conflicts,
        "managers": sorted({c["manager"] for c in conflicts}),
        "objects": sorted({c["object"] for c in conflicts}),
        "fields": sorted({f for c in conflicts for f in c["fields"]}),
        "release_owned": release,
        "release_owned_only": bool(conflicts) and len(release) == len(conflicts),
        "controller_policy_objects": sorted(set(controller)),
        "unhandled": unhandled,
        "unhandled_managers": sorted({c["manager"] for c in unhandled}),
    }


def cmd_helm_conflicts(args):
    try:
        text = open(args.log, encoding="utf-8", errors="replace").read()
    except OSError as e:
        write_json(args.out, {"field_conflicts": False, "error": str(e), "conflicts": [], "managers": [], "objects": [],
                              "fields": [], "release_owned": [], "release_owned_only": False,
                              "controller_policy_objects": [], "unhandled": [], "unhandled_managers": []})
        return
    write_json(args.out, parse_helm_conflicts(text))


# --------------------------------------------------------------------------------------------------------------------
# CRD snapshots (compare the live CRDs after rollback with the previous release's snapshot).

def strip_descriptions(v):
    """Copy of a CRD spec without description texts (the 0.9.0 ToolHive CRD change is descriptions only)."""
    if isinstance(v, dict):
        return {k: strip_descriptions(x) for k, x in v.items() if k != "description"}
    if isinstance(v, list):
        return [strip_descriptions(x) for x in v]
    return v


def crds_snapshot():
    p = subprocess.run(["kubectl", "get", "crd", "-o", "json"], capture_output=True, text=True, timeout=60)
    if p.returncode != 0:
        raise RuntimeError((p.stderr or "kubectl get crd failed").strip()[:200])
    doc = json.loads(p.stdout)
    crds = {}
    for item in doc.get("items", []):
        name = (item.get("metadata") or {}).get("name", "")
        spec = item.get("spec") or {}
        raw = json.dumps(spec, sort_keys=True, separators=(",", ":")).encode()
        struct = json.dumps(strip_descriptions(spec), sort_keys=True, separators=(",", ":")).encode()
        crds[name] = {"spec_sha256": hashlib.sha256(raw).hexdigest(),
                      "structure_sha256": hashlib.sha256(struct).hexdigest()}
    return {"crds": crds}


def crd_entry(v):
    if isinstance(v, dict):
        return v.get("spec_sha256", ""), v.get("structure_sha256", "")
    return v, v  # old fixture format: one hash for both


def crds_check(before, after):
    b = before.get("crds", {})
    a = after.get("crds", {})
    missing = sorted(k for k in b if k not in a)
    extra = sorted(k for k in a if k not in b)
    changed = sorted(k for k in b if k in a and crd_entry(b[k])[0] != crd_entry(a[k])[0])
    structural = sorted(k for k in b if k in a and crd_entry(b[k])[1] != crd_entry(a[k])[1])
    compatible = not missing and not structural
    return {"match": compatible, "compatible": compatible, "exact_match": not missing and not extra and not changed,
            "missing": missing, "extra": extra, "changed": changed, "structural_changes": structural,
            "before_count": len(b), "after_count": len(a)}


def cmd_crds_snapshot(args):
    try:
        snap = crds_snapshot()
    except Exception as e:
        snap = {"crds": {}, "error": str(e)}
    write_json(args.out, snap)


def cmd_crds_check(args):
    try:
        before = json.load(open(args.before, encoding="utf-8"))
    except Exception:
        before = {}
    try:
        after = json.load(open(args.after, encoding="utf-8"))
    except Exception:
        after = {}
    write_json(args.out, crds_check(before, after))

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

    pmc = sub.add_parser("mcp-check", help="check a JSON or SSE MCP response (result, no JSON-RPC error, no isError)")
    pmc.add_argument("--file", required=True)
    pmc.set_defaults(func=cmd_mcp_check)

    phc = sub.add_parser("helm-conflicts", help="classify field conflicts in a Helm rollback log")
    phc.add_argument("--log", required=True)
    phc.add_argument("--out", required=True)
    phc.set_defaults(func=cmd_helm_conflicts)

    pcs = sub.add_parser("crds-snapshot", help="snapshot the live CRDs as name -> spec sha256")
    pcs.add_argument("--out", required=True)
    pcs.set_defaults(func=cmd_crds_snapshot)

    pck = sub.add_parser("crds-check", help="compare two CRD snapshots")
    pck.add_argument("--before", required=True)
    pck.add_argument("--after", required=True)
    pck.add_argument("--out", required=True)
    pck.set_defaults(func=cmd_crds_check)

    args = ap.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
