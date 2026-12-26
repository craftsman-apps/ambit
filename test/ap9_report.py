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
    # Python before 3.11 accepts at most 6 fractional digits in fromisoformat; ClickHouse prints 9.
    t = re.sub(r"(\.\d{6})\d+", r"\1", t)
    if t.endswith("Z"):
        t = t[:-1] + "+00:00"
    try:
        d = datetime.datetime.fromisoformat(t)
    except ValueError:
        d = None
    if d is None:
        for fmt in ("%Y-%m-%d %H:%M:%S.%f", "%Y-%m-%d %H:%M:%S"):
            try:
                d = datetime.datetime.strptime(t, fmt)
                break
            except ValueError:
                pass
    if d is None:
        return None
    if d.tzinfo is None:
        d = d.replace(tzinfo=datetime.timezone.utc)
    return d


def parse_ch_time(s):
    """A time as ClickHouse prints it (with a space, UTC) or RFC 3339, as an aware datetime; None when unreadable."""
    return parse_time(s)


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

def stress_step_outcome(stats, max_error_pct=1.0, max_p99_ms=1000.0):
    """The outcome of one stress step: "passed" (valid measurement under both thresholds), "failed" (a valid
    measurement over the error rate or p99 threshold, a breaking point of Ambit), or "invalid" (the sender could not
    sustain the requested rate, or no requests were measured: not a breaking point; the rate is retried within a
    bound). Returns (outcome, reasons)."""
    offered = int(stats.get("offered", 0))
    errors = int(stats.get("errors", 0))
    p99 = float(stats.get("p99_ms", 0.0))
    sender = stats.get("sender")
    invalid = []
    fail = []
    if not isinstance(sender, dict) or sender.get("sustained") is not True:
        if isinstance(sender, dict):
            invalid.append("sender could not sustain the requested rate (planned=%s offered=%s skipped=%s max_lag=%.1f ms)" % (
                sender.get("planned"), sender.get("offered"), sender.get("skipped", 0),
                float(sender.get("max_lag_ms", 0.0))))
        else:
            invalid.append("sender stats are missing")
    if offered <= 0:
        invalid.append("no requests were measured")
    else:
        rate = 100.0 * errors / offered
        if rate > max_error_pct:
            fail.append(f"error rate {rate:.2f}% is over {max_error_pct:g}%")
    if p99 > max_p99_ms:
        fail.append(f"p99 {p99:.1f} ms is over {max_p99_ms:g} ms")
    if invalid:
        return "invalid", invalid + fail
    if fail:
        return "failed", fail
    return "passed", []


def stress_step_verdict(stats, max_error_pct=1.0, max_p99_ms=1000.0):
    """Compatibility helper: True when the step passed with a valid measurement."""
    outcome, _ = stress_step_outcome(stats, max_error_pct, max_p99_ms)
    return outcome == "passed"


def cmd_stress_verdict(args):
    with open(args.stats, encoding="utf-8") as f:
        stats = json.load(f)
    outcome, reasons = stress_step_outcome(stats, args.max_error_pct, args.max_p99_ms)
    if outcome == "passed":
        print("pass")
    elif outcome == "invalid":
        print("invalid: " + "; ".join(reasons))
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
                raise SystemExit(f"stress manifest: want 5 or 6 tab-separated columns, got {line!r}")
            path, rate_s, stats_f, pods_f, dur_s = cols[:5]
            attempt_s = cols[5] if len(cols) > 5 and cols[5] else "1"
            if not attempt_s.isdigit() or int(attempt_s) < 1:
                raise SystemExit(f"stress manifest: attempt must be a positive whole number, got {attempt_s!r}")
            attempt = int(attempt_s)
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
            skipped = int(stats.get("skipped", 0))
            if skipped == 0 and isinstance(stats.get("sender"), dict):
                skipped = int(stats["sender"].get("skipped", 0) or 0)
            errors = int(stats.get("errors", 0))
            p99 = float(stats.get("p99_ms", 0.0))
            outcome, why = stress_step_outcome(stats, args.max_error_pct, args.max_p99_ms)
            step = {
                "rate": rate,
                "attempt": attempt,
                "outcome": outcome,
                "valid_measurement": outcome != "invalid",
                "step_seconds": float(dur_s),
                "sender": stats.get("sender"),
                "offered": offered,
                "skipped": skipped,
                "completed": int(stats.get("completed", 0)),
                "errors": errors,
                "error_rate_pct": round(100.0 * errors / offered, 3) if offered else 0.0,
                "p50_ms": round(float(stats.get("p50_ms", 0.0)), 1),
                "p95_ms": round(float(stats.get("p95_ms", 0.0)), 1),
                "p99_ms": round(p99, 1),
                "statuses": stats.get("statuses", {}),
                "passed": outcome == "passed",
                "fail_reasons": why if outcome == "failed" else [],
                "invalid_reasons": why if outcome == "invalid" else [],
                "limiting_pod": choose_limiter(pods_doc) if (pods_doc and outcome == "failed") else None,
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
        invalid_steps = 0
        last_step = steps[-1] if steps else None
        for step in steps:
            if step["outcome"] == "passed":
                last_passed = step["rate"]
            elif step["outcome"] == "invalid":
                invalid_steps += 1
            elif step["outcome"] == "failed":
                if first_failed is None:
                    first_failed = step["rate"]
                    failed_step = step
        # A sender-limited step is an invalid measurement, not a breaking point: if the last attempt at a rate was
        # invalid, the breaking point is unknown (the rate is retried within SENDER_ATTEMPTS in test/stress.sh).
        measurement_valid = bool(last_step and last_step["outcome"] != "invalid")
        if not measurement_valid:
            first_failed = None
            failed_step = None
        limiter = None
        if failed_step and failed_step.get("limiting_pod"):
            limiter = dict(failed_step["limiting_pod"])
            limiter["rate"] = failed_step["rate"]
        bp = {
            "last_passed_rate": last_passed,
            "first_failed_rate": first_failed,
            "limiting_pod": limiter,
            "known": bool(measurement_valid and first_failed is not None),
            "measurement_valid": measurement_valid,
            "invalid_steps": invalid_steps,
        }
        out_paths[path] = {
            "steps": steps,
            "last_passed_rate": last_passed,
            "first_failed_rate": first_failed,
            "measurement_valid": measurement_valid,
            "invalid_steps": invalid_steps,
            "breaking_point": bp,
        }
        if not measurement_valid and last_step is not None:
            why = "; ".join(last_step.get("invalid_reasons") or [])
            problems.append(f"{path}: measurement invalid at rate {last_step['rate']} after {last_step['attempt']} attempt(s): {why}")
        elif first_failed is None:
            problems.append(f"{path} passed every step up to rate {steps[-1]['rate'] if steps else 'none'}")
    # The release suite needs a valid breaking-point measurement for both release paths.
    expected_paths = ["llm-key", "mcp-mask"]
    settings = meta.get("settings") or {}
    if isinstance(settings.get("paths"), str) and settings["paths"].split():
        expected_paths = settings["paths"].split()
    for path in expected_paths:
        if path not in out_paths:
            problems.append(f"{path}: no steps were recorded")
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
        "fail_if": f"a valid step fails when errors/offered > {args.max_error_pct:g}% or p99 > {args.max_p99_ms:g} ms; a step whose sender could not sustain the requested rate is an invalid measurement (retried up to SENDER_ATTEMPTS) and leaves the breaking point unknown",
        "limiter_rule": "first an OOMKilled or restarted watched pod, then a pod at 80% or more of a memory or CPU limit, then the highest CPU use, then the highest memory use",
    }
    doc["paths"] = out_paths
    write_json(args.out, doc)


# --------------------------------------------------------------------------------------------------------------------
# Restarts under load.

CONSOLE_SHUTDOWN_NOTE_MEASURED = (
    "Console audit record loss is MEASURED during a planned console stop: a small load of unauthenticated "
    "console API requests (GET /api/keys, one every CONSOLE_INTERVAL seconds) writes one refusal record each "
    "(ambit.kind='refusal', area console-api, reason not-signed-in); the suite compares the requests the console "
    "answered (401) with the refusal records stored and counts any difference as lost console audit records. Known "
    "behaviour of issue #394 is visible here: the console writes its own audit records (MCP app request and approval "
    "records, console test presses, refusal records), waits up to 10 s for running requests when it stops, then "
    "closes its recorder, and a record queued after that is dropped, counted in "
    "ambit_console_audit_send_failures_total{reason=\"closed\"} and alerted by AmbitConsoleAuditSendFailed. A record "
    "of a request that still runs after the 10 s shutdown limit can therefore be lost; the suite reports it and "
    "does not hide it. The console stop's lost_records still count gateway call records only; console records are "
    "reported separately."
)

CONSOLE_SHUTDOWN_NOTE_NOT_MEASURED = (
    "Console audit record loss is NOT MEASURED in this report: its inputs carry no console load or console record "
    "counts (an older report, or a run without a console stop). " + CONSOLE_SHUTDOWN_NOTE_MEASURED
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


def parse_counts_row(cols):
    """A counts row: window, dispatched hashes, matched rows, matched distinct, duplicate rows, duplicate hashes,
    unrelated rows, confirmed, exporter_drained, query_errors, metrics_errors."""
    if len(cols) != 11:
        raise SystemExit(f"restarts counts: want 11 columns (window, dispatched, matched_rows, matched_distinct, "
                         f"duplicate_rows, duplicate_hashes, unrelated_rows, confirmed, exporter_drained, "
                         f"query_errors, metrics_errors), got {cols!r}")

    def num(v):
        return int(v) if v.isdigit() else None

    return {
        "dispatched": num(cols[1]),
        "matched_rows": num(cols[2]),
        "matched_distinct": num(cols[3]),
        "duplicate_rows": num(cols[4]),
        "duplicate_hashes": num(cols[5]),
        "unrelated_rows": num(cols[6]),
        "confirmed": cols[7] == "true",
        "exporter_drained": cols[8] == "true",
        "query_errors": num(cols[9]) or 0,
        "metrics_errors": num(cols[10]) or 0,
    }


KILL_WINDOW_SECONDS = 2.0
GAP_BEFORE_SECONDS = 3.0  # where the console starts an audit-gap record, before the end (internal/console, gapBefore)
GAP_AFTER_SECONDS = 3.0  # how long after a restarted collector's start its record lasts (internal/console, gapAfter)
KILL_END_TOLERANCE_SECONDS = 1.0
GAP_RANGE_TOLERANCE_SECONDS = 1.0
RESTARTS_GAP_PART = {"gateway": "gateway", "guard": "guard", "collector": "collector",
                     "controller": "controller", "auth": "auth"}


def report_is_current(meta):
    """True for the current report format (settings.format_version 2); old reports did not record it."""
    settings = meta.get("settings") if isinstance(meta, dict) else None
    v = settings.get("format_version") if isinstance(settings, dict) else None
    return v == 2 or str(v) == "2"


def parse_optional_int(v):
    if v is None:
        return None
    t = str(v).strip()
    if not t:
        return None
    try:
        return int(t)
    except ValueError:
        return None


def parse_optional_float(v):
    if v is None:
        return None
    t = str(v).strip()
    if not t:
        return None
    try:
        return float(t)
    except ValueError:
        return None


def parse_allow_duplicates(value):
    """None when ALLOW_DUPLICATES was not recorded (an old report), True for 1, False for 0."""
    if value is None:
        return None
    if isinstance(value, bool):
        return value
    s = str(value).strip().lower()
    if s in ("1", "true", "yes"):
        return True
    if s in ("0", "false", "no"):
        return False
    raise SystemExit(f"restarts: ALLOW_DUPLICATES must be 0 or 1, got {value!r}")


def parse_dispatch_time(token):
    t = parse_time(token)
    if t is not None:
        return t
    try:
        return datetime.datetime.fromtimestamp(float(token), tz=datetime.timezone.utc)
    except (TypeError, ValueError, OverflowError):
        return None


def read_gaps_file(path):
    """The per-window audit-gap query results written by test/restarts.sh: wid ok, wid gap ... or wid error ..."""
    out = {}
    for cols in read_tsv(path):
        wid = cols[0] if cols else ""
        st = out.setdefault(wid, {"ok": False, "error": "no result", "gaps": []})
        if len(cols) >= 2 and cols[1] == "ok":
            st.update({"ok": True, "error": "", "gaps": []})
        elif len(cols) >= 2 and cols[1] == "error":
            st.update({"ok": False, "error": " ".join(cols[2:]) or "the query failed", "gaps": []})
        elif len(cols) >= 8 and cols[1] == "gap":
            st["gaps"].append({"id": cols[2], "part": cols[3], "reason": cols[4], "from": cols[5],
                               "to": cols[6], "timestamp": cols[7]})
        else:
            st.update({"ok": False, "error": f"unexpected line {cols!r}", "gaps": []})
    return out


def read_matched_file(path):
    """The per-window distinct hashes found in ClickHouse: wid ok, wid hash H or wid error ..."""
    out = {}
    for cols in read_tsv(path):
        wid = cols[0] if cols else ""
        st = out.setdefault(wid, {"ok": False, "error": "no result", "hashes": set()})
        if len(cols) >= 2 and cols[1] == "ok":
            st.update({"ok": True, "error": "", "hashes": set()})
        elif len(cols) >= 2 and cols[1] == "error":
            st.update({"ok": False, "error": " ".join(cols[2:]) or "the query failed", "hashes": set()})
        elif len(cols) >= 3 and cols[1] == "hash" and re.fullmatch(r"[0-9a-f]{16}", cols[2]):
            st["hashes"].add(cols[2])
        else:
            st.update({"ok": False, "error": f"unexpected matched-hash line {cols!r}", "hashes": set()})
    return out


def read_console_file(path):
    """The per-window console refusal counts: wid ok records suppressed or wid error ..."""
    out = {}
    for cols in read_tsv(path):
        wid = cols[0] if cols else ""
        if len(cols) >= 4 and cols[1] == "ok" and cols[2].isdigit() and cols[3].isdigit():
            out[wid] = {"ok": True, "error": "", "records": int(cols[2]), "suppressed": int(cols[3])}
        elif len(cols) >= 2 and cols[1] == "error":
            out[wid] = {"ok": False, "error": " ".join(cols[2:]) or "the query failed", "records": None, "suppressed": None}
        else:
            out[wid] = {"ok": False, "error": f"unexpected console line {cols!r}", "records": None, "suppressed": None}
    return out


def whole_seconds(t):
    """Seconds since the epoch at the whole-second resolution of an audit-gap record (its from/to are truncated to seconds)."""
    return int(t.replace(microsecond=0).timestamp())


def read_settle_file(path):
    """The seconds each window needed to settle, written by ap9_wait_records: wid seconds confirmed."""
    return {cols[0]: int(cols[1]) for cols in read_tsv(path) if len(cols) >= 2 and cols[1].isdigit()}


def split_gaps_before_suite(gap_status, quiet_started):
    """Takes the audit-gap records that ended before the quiet time started out of gap_status and returns them: they
    are from before this suite (the stress suite before can leave the gateway being killed). Record times have whole
    seconds, so a record that ends in the same second counts as during the suite."""
    first = parse_time(quiet_started) if quiet_started else None
    before = {}
    if first is None:
        return []
    for st in gap_status.values():
        kept = []
        for g in st["gaps"]:
            to_dt = parse_time(g.get("to"))
            if to_dt is not None and whole_seconds(to_dt) < whole_seconds(first):
                before[g.get("id")] = {k: g.get(k) for k in ("id", "part", "reason", "from", "to")}
            else:
                kept.append(g)
        st["gaps"] = kept
    return sorted(before.values(), key=lambda g: (g["from"] or "", g["id"] or ""))


def cmd_restarts(args):
    with open(args.meta, encoding="utf-8") as f:
        meta = json.load(f)
    current_format = report_is_current(meta)
    allow_duplicates = parse_allow_duplicates((meta.get("settings") or {}).get("allow_duplicates"))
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
        container_ended = cols[11] if len(cols) > 11 else ""
        away_raw = cols[12] if len(cols) > 12 else ""
        console_sent_raw = cols[13] if len(cols) > 13 else ""
        console_answered_raw = cols[14] if len(cols) > 14 else ""
        console_before_raw = cols[15] if len(cols) > 15 else ""
        console_after_raw = cols[16] if len(cols) > 16 else ""
        container_ready = cols[17] if len(cols) > 17 else ""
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
                "container_ended": container_ended or None,
                "container_ready": container_ready or None,
                "away_seconds": parse_optional_float(away_raw),
                "console_actions_sent": parse_optional_int(console_sent_raw),
                "console_actions_answered": parse_optional_int(console_answered_raw),
                "console_actions_before_answered": parse_optional_int(console_before_raw),
                "console_actions_after_answered": parse_optional_int(console_after_raw),
                "phases": {},
                "calls_sent": 0,
                "calls_skipped": 0,
                "completed": 0,
                "errors": 0,
                "statuses": {},
                "by_path": {},
                "dispatched_hashes": set(),
                "dispatch_times": {},
                "results": {},
                "dispatch_time_missing": 0,
                "dispatch_time_errors": [],
                "result_missing": 0,
                "result_errors": [],
                "hash_lines": 0,
                "hash_errors": [],
                "load_errors": [],
            }
            order.append(wid)
    for cols in read_tsv(args.stats):
        if len(cols) < 4:
            raise SystemExit(f"restarts stats: want at least 4 columns, got {cols!r}")
        wid, phase, path, stats_f = cols[:4]
        if wid not in windows:
            raise SystemExit(f"restarts stats for unknown window {wid!r}")
        w = windows[wid]
        w["phases"].setdefault(phase, {"calls_sent": 0, "calls_skipped": 0, "statuses": {}, "load_errors": []})
        bp = w["by_path"].setdefault(path, {"calls_sent": 0, "calls_skipped": 0, "completed": 0, "errors": 0, "statuses": {}})
        stats_path = resolve_path(stats_f, manifest_dir)
        try:
            with open(stats_path, encoding="utf-8") as f:
                st = json.load(f)
        except Exception as e:
            msg = f"{phase} {path}: load stats {stats_f} unreadable: {e}"
            w["load_errors"].append(msg)
            w["phases"][phase]["load_errors"].append(msg)
            continue
        offered = int(st.get("offered", 0))
        skipped = int(st.get("skipped", 0) or 0)
        if skipped == 0 and isinstance(st.get("sender"), dict):
            skipped = int(st["sender"].get("skipped", 0) or 0)
        w["calls_sent"] += offered
        w["calls_skipped"] += skipped
        w["completed"] += int(st.get("completed", 0))
        w["errors"] += int(st.get("errors", 0))
        for k, v in (st.get("statuses") or {}).items():
            w["statuses"][str(k)] = w["statuses"].get(str(k), 0) + int(v)
        w["phases"][phase]["calls_sent"] += offered
        w["phases"][phase]["calls_skipped"] += skipped
        for k, v in (st.get("statuses") or {}).items():
            w["phases"][phase]["statuses"][str(k)] = w["phases"][phase]["statuses"].get(str(k), 0) + int(v)
        bp["calls_sent"] += offered
        bp["calls_skipped"] += skipped
        bp["completed"] += int(st.get("completed", 0))
        bp["errors"] += int(st.get("errors", 0))
        for k, v in (st.get("statuses") or {}).items():
            bp["statuses"][str(k)] = bp["statuses"].get(str(k), 0) + int(v)
        # The sessions file: one measured request per line, written by the load tool as hash, dispatch time (RFC 3339
        # UTC with milliseconds) and HTTP status (0 when no HTTP answer arrived), tab-separated. Old files have the
        # hash only (or hash and time); those measurements are reported as not measured for old reports.
        hash_path = re.sub(r"\.json$", ".hashes", stats_path) if stats_path.endswith(".json") else stats_path + ".hashes"
        try:
            with open(hash_path, encoding="utf-8") as hf:
                lines = [x.strip() for x in hf if x.strip()]
        except Exception as e:
            msg = f"{phase} {path}: session hashes file missing: {e}"
            w["hash_errors"].append(msg)
            continue
        for line in lines:
            parts = line.split()
            h = parts[0]
            if not re.fullmatch(r"[0-9a-f]{16}", h):
                w["hash_errors"].append(f"{phase} {path}: invalid session hash {h!r}")
                continue
            w["hash_lines"] += 1
            if h in w["dispatched_hashes"]:
                w["hash_errors"].append(f"{phase} {path}: session hash {h} appears more than once")
                continue
            w["dispatched_hashes"].add(h)
            if len(parts) >= 2:
                dt = parse_dispatch_time(parts[1])
                if dt is None:
                    w["dispatch_time_errors"].append(f"{phase} {path}: invalid dispatch time {parts[1]!r} for hash {h}")
                    w["dispatch_time_missing"] += 1
                else:
                    w["dispatch_times"][h] = dt
            else:
                w["dispatch_time_missing"] += 1
            if len(parts) >= 3:
                try:
                    w["results"][h] = int(parts[2])
                except ValueError:
                    w["result_errors"].append(f"{phase} {path}: invalid request result {parts[2]!r} for hash {h}")
                    w["result_missing"] += 1
            else:
                w["result_missing"] += 1
    counts = {}
    for cols in read_tsv(args.counts):
        if len(cols) < 11:
            raise SystemExit(f"restarts counts: want 11 columns (window, dispatched, matched_rows, matched_distinct, "
                             f"duplicate_rows, duplicate_hashes, unrelated_rows, confirmed, exporter_drained, "
                             f"query_errors, metrics_errors), got {cols!r}")
        counts[cols[0]] = parse_counts_row(cols)
    hashes = {}
    if args.hashes and os.path.exists(args.hashes):
        for cols in read_tsv(args.hashes):
            if len(cols) >= 2:
                hashes[cols[0]] = cols[1]
    gap_status = read_gaps_file(args.gaps) if args.gaps and os.path.exists(args.gaps) else {}
    matched_status = read_matched_file(args.matched) if args.matched and os.path.exists(args.matched) else {}
    console_status = read_console_file(args.console) if args.console and os.path.exists(args.console) else {}
    settle = read_settle_file(args.settle) if args.settle and os.path.exists(args.settle) else {}
    quiet_started = next((windows[w]["window_started"] for w in order if windows[w]["kind"] == "quiet"), "")
    gaps_before = split_gaps_before_suite(gap_status, quiet_started)
    for g in gaps_before:
        print(f"audit-gap record from before the suite (information): {g['part']}/{g['reason']} from {g['from']} "
              f"to {g['to']} ({g['id']})")

    out_windows = []
    totals = {"calls_sent": 0, "calls_skipped": 0, "completed": 0, "errors": 0, "statuses": {},
              "records_stored": 0, "records_distinct": 0, "missing_records": 0, "duplicate_records": 0,
              "duplicate_hashes": 0, "lost_records": 0, "extra_records": 0,
              "not_connected_requests": 0, "not_connected_without_record": 0,
              "unanswered_requests": 0, "unanswered_without_record": 0,
              "planned_lost_records": 0, "audit_gap_records": 0, "store_away_gap_records": 0,
              "console_actions_answered": 0, "console_records_stored": 0, "console_records_lost": 0,
              "unrelated_session_rows": 0, "unconfirmed_windows": []}
    quiet = None
    problems = []
    console_measured_any = False
    if current_format and allow_duplicates is None:
        problems.append("ALLOW_DUPLICATES was not recorded in settings")
    # Audit-gap records are queried over a wider window, so a record can be listed at later stops too. A record
    # belongs to one stop only: the latest-started stop that listed it and began at or before the record's from time
    # (1 s tolerance for whole-second record times). A record that belongs to no stop still fails the run.
    stop_starts = []
    for wid in order:
        w = windows[wid]
        if w["kind"] == "quiet":
            continue
        ws_dt = parse_time(w["window_started"]) if w["window_started"] else None
        stop_starts.append((wid, ws_dt))
    gap_occurrences = {}
    for wid, st in gap_status.items():
        if not st or not st["ok"]:
            continue
        for g in st["gaps"]:
            gid = g.get("id")
            info = gap_occurrences.setdefault(gid, {"record": g, "wids": []})
            if wid not in info["wids"]:
                info["wids"].append(wid)
    gap_owner = {}
    for gid, info in gap_occurrences.items():
        g = info["record"]
        from_dt = parse_time(g.get("from"))
        candidates = []
        if from_dt is not None:
            for wid, ws_dt in stop_starts:
                if wid in info["wids"] and ws_dt is not None and from_dt >= ws_dt - datetime.timedelta(seconds=KILL_END_TOLERANCE_SECONDS):
                    candidates.append((ws_dt, wid))
        if candidates:
            candidates.sort()
            gap_owner[gid] = candidates[-1][1]
        else:
            listed = ", ".join(info["wids"]) or "no stop"
            problems.append(f"audit-gap record {gid} ({g.get('part')}/{g.get('reason')}, from {g.get('from')}) "
                            f"belongs to no stop (listed at {listed})")
    for wid in order:
        w = windows[wid]
        c = counts.get(wid)
        if c is None:
            c = {"dispatched": None, "matched_rows": None, "matched_distinct": None, "duplicate_rows": None,
                 "duplicate_hashes": None, "unrelated_rows": None, "confirmed": False, "exporter_drained": False,
                 "query_errors": 0, "metrics_errors": 0}
        dispatched_hashes = len(w["dispatched_hashes"])
        matched_st = matched_status.get(wid)
        matched_ok = matched_st is not None and matched_st["ok"]
        matched_error = matched_st["error"] if matched_st is not None and not matched_st["ok"] else None
        count_error = None
        if c["confirmed"] and c["dispatched"] is not None and c["dispatched"] != dispatched_hashes:
            count_error = (f"count query joined {c['dispatched']} dispatched hashes but the window has "
                           f"{dispatched_hashes} dispatched requests")
        if dispatched_hashes != w["calls_sent"]:
            msg = (f"session hash count {dispatched_hashes} does not match dispatched requests {w['calls_sent']}")
            if msg not in w["hash_errors"]:
                w["hash_errors"].append(msg)
        confirmed = bool(c["confirmed"] and not count_error and not w["hash_errors"] and not w["load_errors"])
        rows, distinct = c["matched_rows"], c["matched_distinct"]
        if confirmed and (rows is None or distinct is None):
            count_error = "the count is confirmed but matched_rows or matched_distinct is missing"
            confirmed = False
        matched_set = matched_st["hashes"] if matched_ok else None
        if confirmed and matched_ok:
            missing_set = set(w["dispatched_hashes"]) - matched_set
            if len(missing_set) != dispatched_hashes - distinct:
                count_error = (f"the matched hash set gives {len(missing_set)} missing hashes but the counts give "
                               f"{dispatched_hashes - distinct}")
                confirmed = False
        results_measured = all(h in w["results"] for h in w["dispatched_hashes"])
        not_connected_requests = (sum(1 for h in w["dispatched_hashes"] if w["results"].get(h) == 0)
                                  if results_measured else None)
        unanswered_requests = (sum(1 for h in w["dispatched_hashes"] if w["results"].get(h) == -1)
                               if results_measured else None)
        answered = sum(v for k, v in w["statuses"].items() if k not in ("0", "-1"))
        unanswered = sum(v for k, v in w["statuses"].items() if k in ("0", "-1"))
        if confirmed and rows is not None and distinct is not None:
            duplicate = rows - distinct
            missing = dispatched_hashes - distinct
            extra_distinct = 0
        else:
            duplicate = missing = extra_distinct = None
        missing_hashes = None
        if confirmed and missing is not None:
            if matched_ok:
                missing_hashes = sorted(set(w["dispatched_hashes"]) - matched_set)
            elif missing == 0:
                missing_hashes = []
        not_connected_without_record = None
        unanswered_without_record = None
        lost_records_count = None
        if missing is not None:
            if missing_hashes is not None and results_measured:
                not_connected_without_record = sum(1 for h in missing_hashes if w["results"].get(h) == 0)
                unanswered_without_record = sum(1 for h in missing_hashes if w["results"].get(h) == -1)
                lost_records_count = missing - not_connected_without_record
            elif missing_hashes is not None:
                not_connected_without_record = 0 if results_measured else None
                unanswered_without_record = 0 if results_measured else None
                lost_records_count = missing
            else:
                lost_records_count = missing
        lost_hashes = None
        if missing_hashes is not None:
            if results_measured:
                lost_hashes = [h for h in missing_hashes if w["results"].get(h) != 0]
            else:
                lost_hashes = list(missing_hashes)
        lost_ans = None
        if confirmed and rows is not None and distinct is not None:
            if results_measured and missing_hashes is not None:
                lost_ans = sum(1 for h in missing_hashes if w["results"].get(h, 0) > 0)
            else:
                lost_ans = max(0, answered - distinct)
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
            "calls_skipped": w["calls_skipped"],
            "completed": w["completed"],
            "errors": w["errors"],
            "answered": answered,
            "not_answered": unanswered,
            "statuses": dict(sorted(w["statuses"].items(), key=lambda kv: int(kv[0]) if kv[0].isdigit() else 999)),
            "dispatched_session_hashes": dispatched_hashes,
            "records_stored": rows,
            "records_distinct": distinct,
            "duplicate_records": duplicate,
            "duplicate_hashes": c["duplicate_hashes"],
            "missing_records": missing,
            "extra_distinct_records": extra_distinct,
            "lost_records": lost_records_count,
            "not_connected_requests": not_connected_requests,
            "not_connected_without_record": not_connected_without_record,
            "unanswered_requests": unanswered_requests,
            "unanswered_without_record": unanswered_without_record,
            "extra_records": extra_distinct,
            "lost_answered_records": lost_ans,
            "unrelated_session_rows": c["unrelated_rows"],
            "count_confirmed": confirmed,
            "exporter_drained": c["exporter_drained"],
            "count_error": count_error,
            "query_errors": c["query_errors"],
            "metrics_errors": c["metrics_errors"],
            "incomplete_count": not confirmed,
            "settle_seconds": settle.get(wid),
            "load_errors": w["load_errors"],
            "hash_errors": w["hash_errors"],
            "dispatch_time_errors": w["dispatch_time_errors"],
            "result_errors": w["result_errors"],
            "by_path": w["by_path"],
            "phases": w["phases"],
        }
        win_problems = []
        if w["id"] == "quiet" and w["error"]:
            problems.append(f"quiet run: {w['error']}")
        if w["load_errors"] or w["hash_errors"]:
            problems.append(f"{w['id']}: " + "; ".join((w["load_errors"] + w["hash_errors"])[:2]))
        if w["dispatch_time_errors"]:
            problems.append(f"{w['id']}: " + "; ".join(w["dispatch_time_errors"][:2]))
        if w["result_errors"]:
            problems.append(f"{w['id']}: " + "; ".join(w["result_errors"][:2]))
        if not confirmed:
            extra = f", count_error={count_error}" if count_error else ""
            problems.append(f"{w['id']}: audit record count was not confirmed (query_errors={c['query_errors']}, "
                            f"metrics_errors={c['metrics_errors']}, exporter_drained={c['exporter_drained']}, "
                            f"rows={rows}, distinct={distinct}{extra})")
        if matched_error:
            win_problems.append(f"{w['id']}: the matched hash query failed: {matched_error}")
        elif current_format and not matched_ok:
            win_problems.append(f"{w['id']}: matched hashes were not measured (no result was recorded)")
        if current_format and w["dispatch_time_missing"]:
            win_problems.append(f"{w['id']}: no dispatch time was recorded for {w['dispatch_time_missing']} dispatched request(s)")
        if current_format and w["result_missing"]:
            win_problems.append(f"{w['id']}: no request result was recorded for {w['result_missing']} dispatched request(s)")
        if w["kind"] == "quiet":
            out["passed"] = (w["calls_sent"] > 0 and confirmed and lost_records_count == 0 and duplicate == 0 and extra_distinct == 0)
            quiet = out
            for msg in win_problems:
                problems.append(msg)
            if w["calls_sent"] <= 0:
                problems.append("quiet run sent no requests")
            elif confirmed:
                if lost_records_count:
                    problems.append(f"quiet run is missing {lost_records_count} of {w['calls_sent']} audit records")
                if duplicate:
                    problems.append(f"quiet run has {duplicate} duplicate audit records")
                if extra_distinct:
                    problems.append(f"quiet run has {extra_distinct} more distinct records than calls sent")
        else:
            sp = []

            def stop_problem(msg):
                problems.append(msg)
                sp.append(msg)

            for msg in win_problems:
                stop_problem(msg)
            planned = w["method"] != "crictl-kill"
            container_end_dt = parse_time(w["container_ended"]) if w["container_ended"] else None
            out["planned"] = planned
            out["container_ended"] = w["container_ended"]
            out["container_ready"] = w["container_ready"]
            # Only a killed collector can lose records after its end: what is sent to it before the replacement is ready.
            # The senders of every other part end with it.
            ready_dt = None
            if w["target"] == "collector" and w["container_ready"]:
                ready_dt = parse_time(w["container_ready"])
            out["away_seconds"] = w["away_seconds"]
            out["away_seconds_expected"] = None
            out["console_actions_sent"] = w["console_actions_sent"]
            out["console_actions_answered"] = w["console_actions_answered"]
            out["console_actions_before_answered"] = w["console_actions_before_answered"]
            out["console_actions_after_answered"] = w["console_actions_after_answered"]
            out["kill_window_seconds"] = None if planned else KILL_WINDOW_SECONDS
            out["kill_end_tolerance_seconds"] = None if planned else KILL_END_TOLERANCE_SECONDS
            if w["error"]:
                stop_problem(f"stop {w['id']}: {w['error']}")
            elif w["ready_after_seconds"] is None:
                stop_problem(f"stop {w['id']} did not record when the pod became ready")
            # Point 15: the away time of a scale stop must be recorded and at least what the stop asks for.
            away_min = re.fullmatch(r"clickhouse:(\d+)m", str(w["id"] or ""))
            if planned and w["method"] == "scale":
                away_expected = int(away_min.group(1)) * 60 if away_min else None
                out["away_seconds_expected"] = away_expected
                if away_expected is None:
                    if current_format:
                        stop_problem(f"stop {w['id']}: cannot tell how long ClickHouse should be away (id is not clickhouse:<minutes>m)")
                elif w["away_seconds"] is None:
                    stop_problem(f"stop {w['id']}: away_seconds was not recorded")
                elif w["away_seconds"] < away_expected - 0.1:
                    stop_problem(f"stop {w['id']}: was away {w['away_seconds']} s, want at least {away_expected} s")
            # Point 10: successful calls on both paths, without 401 answers (expired token).
            if current_format:
                for path_name in ("llm-key", "mcp-mask"):
                    bp = w["by_path"].get(path_name)
                    if not isinstance(bp, dict) or int(bp.get("completed", 0) or 0) <= 0:
                        stop_problem(f"stop {w['id']}: no successful calls on path {path_name} (completed 0)")
                    if isinstance(bp, dict):
                        n401 = int((bp.get("statuses") or {}).get("401", 0) or 0)
                        if n401 > 0:
                            stop_problem(f"stop {w['id']}: path {path_name} got {n401} 401 responses (expired or invalid token)")
            # Rule 1: a planned stop must lose no gateway call record.
            if planned and confirmed:
                totals["planned_lost_records"] += lost_records_count or 0
                if lost_records_count:
                    stop_problem(f"stop {w['id']} lost {lost_records_count} audit records (a planned stop must lose none)")
            # Rule 2: duplicates in a planned stop fail with ALLOW_DUPLICATES=0; old reports did not record the setting.
            duplicate_ok = None
            duplicate_problem = ""
            if planned and confirmed and duplicate is not None:
                if allow_duplicates is None:
                    duplicate_problem = "not measured: ALLOW_DUPLICATES was not recorded"
                elif duplicate > 0 and not allow_duplicates:
                    duplicate_ok = False
                    duplicate_problem = f"stored {duplicate} duplicate audit records with ALLOW_DUPLICATES=0"
                    stop_problem(f"stop {w['id']} {duplicate_problem}")
                else:
                    duplicate_ok = True
            out["duplicate_ok"] = duplicate_ok
            out["duplicate_problem"] = duplicate_problem
            # Rule 3a: audit-gap records.
            gap_st = gap_status.get(wid)
            gap_fields = {
                "gap_measured": False, "gap_expected": not planned, "gap_ok": None,
                "gap_records_count": None, "gap_records": [], "gap_record": None,
                "gap_problem": "not measured: no audit-gap query result was recorded for this stop",
                "gap_covers_lost_records": None, "gap_uncovered_lost_records": None,
                "gap_coverage_problem": "", "gap_range_ok": None,
                "gap_allowed_reasons": [], "store_away_gap_records": 0,
            }
            if gap_st is None:
                if current_format:
                    stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
            elif not gap_st["ok"]:
                gap_fields["gap_problem"] = f"the audit-gap query failed: {gap_st['error']}"
                stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
            else:
                recs = []
                seen_gap_ids = set()
                for g in gap_st["gaps"]:
                    gid = g.get("id")
                    if gap_owner.get(gid) == wid and gid not in seen_gap_ids:
                        seen_gap_ids.add(gid)
                        recs.append(g)
                gap_fields["gap_measured"] = True
                gap_fields["gap_records_count"] = len(recs)
                gap_fields["gap_records"] = recs
                totals["audit_gap_records"] += len(recs)
                if planned:
                    # Point 9: at collector+clickhouse only store-away is allowed; all other planned stops forbid any.
                    allowed_store_away = w["target"] == "collector+clickhouse" or w["id"] == "collector+clickhouse"
                    if allowed_store_away:
                        gap_fields["gap_allowed_reasons"] = ["store-away"]
                        sa = sum(1 for g in recs if g.get("reason") == "store-away")
                        gap_fields["store_away_gap_records"] = sa
                        totals["store_away_gap_records"] += sa
                        bad = [g for g in recs if g.get("reason") != "store-away"]
                        if bad:
                            desc = ", ".join(f"{g.get('part')}/{g.get('reason')}" for g in bad[:4])
                            gap_fields["gap_ok"] = False
                            gap_fields["gap_problem"] = (f"a planned stop gave {len(bad)} audit-gap record(s) that are not "
                                                         f"store-away ({desc})")
                            stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
                        else:
                            gap_fields["gap_ok"] = True
                            gap_fields["gap_problem"] = ""
                    else:
                        if recs:
                            desc = ", ".join(f"{g.get('part')}/{g.get('reason')}" for g in recs[:4])
                            gap_fields["gap_ok"] = False
                            gap_fields["gap_problem"] = f"a planned stop gave {len(recs)} audit-gap record(s) ({desc})"
                            stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
                        else:
                            gap_fields["gap_ok"] = True
                            gap_fields["gap_problem"] = ""
                else:
                    want_part = RESTARTS_GAP_PART.get(w["target"], w["target"])
                    if len(recs) != 1 or recs[0].get("part") != want_part:
                        if len(recs) == 1:
                            msg = f"the audit-gap record is for part {recs[0].get('part')!r}, want {want_part!r}"
                        else:
                            msg = f"a kill stop gave {len(recs)} audit-gap record(s), want exactly 1 for part {want_part!r}"
                        gap_fields["gap_ok"] = False
                        gap_fields["gap_problem"] = msg
                        stop_problem(f"stop {w['id']}: {msg}")
                    elif recs[0].get("reason") != "unclean-stop":
                        gap_fields["gap_ok"] = False
                        gap_fields["gap_problem"] = (f"the audit-gap record has reason {recs[0].get('reason')!r}, "
                                                     "want 'unclean-stop'")
                        stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
                    else:
                        gap_fields["gap_ok"] = True
                        gap_fields["gap_problem"] = ""
                        gap_fields["gap_record"] = recs[0]
                    # Point 7: the time range must be from <= to, near end-3 s and near the container end.
                    if len(recs) == 1:
                        gr = recs[0]
                        gf, gt = parse_time(gr.get("from")), parse_time(gr.get("to"))
                        range_problem = None
                        range_ok = False
                        if gf is None or gt is None:
                            range_problem = "the audit-gap record has no readable time range"
                        elif gf > gt:
                            range_problem = "the audit-gap record has from after to"
                        elif container_end_dt is None:
                            range_problem = "the audit-gap record cannot be checked without the container end time"
                        else:
                            exp_to = container_end_dt
                            latest_to = exp_to  # the collector's record lasts until its replacement takes records
                            if ready_dt is not None:
                                latest_to = max(exp_to, ready_dt + datetime.timedelta(seconds=GAP_AFTER_SECONDS))
                            exp_from = container_end_dt - datetime.timedelta(seconds=GAP_BEFORE_SECONDS)
                            if not (-GAP_RANGE_TOLERANCE_SECONDS <= (gt - exp_to).total_seconds()
                                    <= (latest_to - exp_to).total_seconds() + GAP_RANGE_TOLERANCE_SECONDS):
                                range_problem = (f"the audit-gap record ends {gr.get('to')} which is not within "
                                                 f"{GAP_RANGE_TOLERANCE_SECONDS:g} s of the container end {w['container_ended']}")
                            elif abs((gf - exp_from).total_seconds()) > GAP_RANGE_TOLERANCE_SECONDS:
                                range_problem = (f"the audit-gap record starts {gr.get('from')} which is not within "
                                                 f"{GAP_RANGE_TOLERANCE_SECONDS:g} s of {GAP_BEFORE_SECONDS:g} s before "
                                                 f"the container end {w['container_ended']}")
                            else:
                                range_ok = True
                        gap_fields["gap_range_ok"] = range_ok
                        if not range_ok:
                            if gap_fields["gap_ok"] is True:
                                gap_fields["gap_ok"] = False
                            gap_fields["gap_problem"] = ((gap_fields["gap_problem"] + "; ") if gap_fields["gap_problem"] else "") + (range_problem or "invalid range")
                            stop_problem(f"stop {w['id']}: {range_problem}")
            out.update(gap_fields)
            # Rule 3b: kill window and gap coverage.
            kill_fields = {
                "kill_recency_measured": None, "kill_recency_ok": None, "kill_recency_problem": "",
                "lost_records_within_kill_window": None, "lost_records_outside_kill_window": None,
                "lost_records_without_time": None, "lost_records_max_seconds_before_end": None,
            }
            if not planned:
                lost_times = None
                if lost_hashes is not None:
                    times = w["dispatch_times"]
                    if all(h in times for h in lost_hashes):
                        lost_times = [times[h] for h in lost_hashes]
                recency_measurable = False
                if confirmed and missing is not None and matched_ok and container_end_dt is not None and lost_times is not None:
                    recency_measurable = True
                if recency_measurable:
                    times = w["dispatch_times"]
                    within = outside = without = 0
                    after_end = KILL_END_TOLERANCE_SECONDS
                    if ready_dt is not None:
                        after_end = max(after_end, (ready_dt - container_end_dt).total_seconds())
                    ages = []
                    for h in lost_hashes:
                        t = times.get(h)
                        if t is None:
                            without += 1
                            continue
                        age = (container_end_dt - t).total_seconds()
                        ages.append(age)
                        if -after_end <= age <= KILL_WINDOW_SECONDS + KILL_END_TOLERANCE_SECONDS:
                            within += 1
                        else:
                            outside += 1
                    if without > 0:
                        kill_fields["kill_recency_problem"] = f"not measured: no dispatch time for {without} lost record(s)"
                        kill_fields["lost_records_without_time"] = without
                    else:
                        kill_fields["kill_recency_measured"] = True
                        kill_fields["kill_recency_ok"] = (outside == 0)
                        kill_fields["lost_records_within_kill_window"] = within
                        kill_fields["lost_records_outside_kill_window"] = outside
                        kill_fields["lost_records_without_time"] = 0
                        kill_fields["lost_records_max_seconds_before_end"] = round(max(ages), 3) if ages else None
                        if outside:
                            oldest = max(ages)
                            if oldest > KILL_WINDOW_SECONDS + KILL_END_TOLERANCE_SECONDS:
                                why = (f"{outside} lost record(s) were sent more than {KILL_WINDOW_SECONDS:g} s before the "
                                       f"container ended (oldest {oldest:.1f} s before; allowed 1 s tolerance)")
                            else:
                                why = (f"{outside} lost record(s) were sent outside the kill window around the container end "
                                       f"(oldest {oldest:.1f} s before; allowed 1 s tolerance)")
                            kill_fields["kill_recency_problem"] = why
                            stop_problem(f"stop {w['id']}: {why}")
                        else:
                            kill_fields["kill_recency_problem"] = ""
                else:
                    if matched_error:
                        kill_fields["kill_recency_problem"] = f"the matched hash query failed: {matched_error}"
                    elif container_end_dt is None:
                        kill_fields["kill_recency_problem"] = "not measured: the container end time was not recorded"
                    elif not matched_ok:
                        kill_fields["kill_recency_problem"] = "not measured: matched hashes were not recorded for this stop"
                    elif lost_hashes is None:
                        kill_fields["kill_recency_problem"] = "not measured: lost record identities were not recorded for this stop"
                    elif lost_times is None:
                        kill_fields["kill_recency_problem"] = "not measured: dispatch times were not recorded for the lost records"
                    elif not confirmed or missing is None:
                        kill_fields["kill_recency_problem"] = "not measured: the audit record count was not confirmed"
                    else:
                        kill_fields["kill_recency_problem"] = "not measured: the kill window could not be checked"
                    if current_format:
                        stop_problem(f"stop {w['id']}: {kill_fields['kill_recency_problem']}")
                if gap_fields.get("gap_ok") is True and confirmed and missing is not None:
                    if lost_times is None:
                        gap_fields["gap_coverage_problem"] = "not measured: lost record times or matched hashes were not recorded"
                        if current_format:
                            stop_problem(f"stop {w['id']}: {gap_fields['gap_coverage_problem']}")
                    else:
                        gr = gap_fields.get("gap_record") or {}
                        gf, gt = parse_time(gr.get("from")), parse_time(gr.get("to"))
                        if gf is None or gt is None:
                            gap_fields["gap_ok"] = False
                            gap_fields["gap_problem"] = "the audit-gap record has no readable time range"
                            stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
                        else:
                            fsec, tsec = whole_seconds(gf), whole_seconds(gt)
                            uncovered = sum(1 for t in lost_times if not (fsec <= whole_seconds(t) <= tsec))
                            gap_fields["gap_covers_lost_records"] = (uncovered == 0)
                            gap_fields["gap_uncovered_lost_records"] = uncovered
                            if uncovered:
                                gap_fields["gap_ok"] = False
                                gap_fields["gap_problem"] = f"the audit-gap record does not cover {uncovered} lost record(s)"
                                stop_problem(f"stop {w['id']}: {gap_fields['gap_problem']}")
                out.update(gap_fields)
            out.update(kill_fields)
            # Rule 5: the console's own records during a planned console stop.
            cst = console_status.get(wid)
            c_before = w["console_actions_before_answered"]
            c_after = w["console_actions_after_answered"]
            console_stop = planned and (w["target"] == "console" or w["id"] == "console")
            console_fields = {
                "console_measured": False,
                "console_actions_sent": w["console_actions_sent"],
                "console_actions_answered": w["console_actions_answered"],
                "console_actions_before_answered": c_before,
                "console_actions_after_answered": c_after,
                "console_records_stored": None, "console_records_suppressed": None,
                "console_records_lost": None, "console_records_extra": None,
                "console_problem": "not measured: no console load in this stop",
            }
            console_here = (w["console_actions_sent"] is not None or w["console_actions_answered"] is not None
                            or c_before is not None or c_after is not None or cst is not None or console_stop)
            if console_here:
                if cst is None:
                    console_fields["console_problem"] = "not measured: no console record query result was recorded for this stop"
                    if current_format and console_stop:
                        stop_problem(f"stop {w['id']}: {console_fields['console_problem']}")
                elif not cst["ok"]:
                    console_fields["console_problem"] = f"the console record query failed: {cst['error']}"
                    stop_problem(f"stop {w['id']}: {console_fields['console_problem']}")
                else:
                    if console_stop and (c_before is None or c_after is None or c_before <= 0 or c_after <= 0):
                        if c_before is None or c_after is None:
                            if current_format:
                                console_fields["console_problem"] = (
                                    f"not measured: no console request was answered before and after the stop "
                                    f"(before={c_before if c_before is not None else 0}, "
                                    f"after={c_after if c_after is not None else 0})")
                                stop_problem(f"stop {w['id']}: {console_fields['console_problem']}")
                        else:
                            console_fields["console_problem"] = (
                                f"not measured: no console request was answered before and after the stop "
                                f"(before={c_before}, after={c_after})")
                            stop_problem(f"stop {w['id']}: {console_fields['console_problem']}")
                    elif not console_stop and c_before is not None and (c_before <= 0 or (c_after or 0) <= 0):
                        console_fields["console_problem"] = "not measured: no console request was answered before and after the stop"
                    else:
                        answered_c = w["console_actions_answered"] or 0
                        stored_c, suppressed_c = cst["records"], cst["suppressed"]
                        lost_c = max(0, answered_c - stored_c - suppressed_c)
                        extra_c = max(0, stored_c + suppressed_c - answered_c)
                        console_fields.update({
                            "console_measured": True, "console_records_stored": stored_c,
                            "console_records_suppressed": suppressed_c, "console_records_lost": lost_c,
                            "console_records_extra": extra_c, "console_problem": "",
                        })
                        console_measured_any = True
                        totals["console_actions_answered"] += answered_c
                        totals["console_records_stored"] += stored_c
                        totals["console_records_lost"] += lost_c
                        if lost_c:
                            console_fields["console_problem"] = (
                                f"lost {lost_c} console audit record(s) (actions answered {answered_c}, records stored "
                                f"{stored_c}, suppressed {suppressed_c})")
                            stop_problem(f"stop {w['id']}: {console_fields['console_problem']}")
                        if extra_c:
                            msg = f"{extra_c} console audit record(s) more than the console actions answered ({answered_c})"
                            stop_problem(f"stop {w['id']}: {msg}")
                            console_fields["console_problem"] = (
                                (console_fields["console_problem"] + "; ") if console_fields["console_problem"] else "") + msg
                        if suppressed_c:
                            msg = f"the console load suppressed {suppressed_c} refusals; raise CONSOLE_INTERVAL"
                            stop_problem(f"stop {w['id']}: {msg}")
                            console_fields["console_problem"] = (
                                (console_fields["console_problem"] + "; ") if console_fields["console_problem"] else "") + msg
            out.update(console_fields)
            out["problems"] = sp
            out_windows.append(out)
            totals["calls_sent"] += w["calls_sent"]
            totals["calls_skipped"] += w["calls_skipped"]
            totals["completed"] += w["completed"]
            totals["errors"] += w["errors"]
            for k, v in w["statuses"].items():
                totals["statuses"][k] = totals["statuses"].get(k, 0) + v
            if not_connected_requests is not None:
                totals["not_connected_requests"] += not_connected_requests
            if not_connected_without_record is not None:
                totals["not_connected_without_record"] += not_connected_without_record
            if unanswered_requests is not None:
                totals["unanswered_requests"] += unanswered_requests
            if unanswered_without_record is not None:
                totals["unanswered_without_record"] += unanswered_without_record
            if confirmed and rows is not None and distinct is not None:
                totals["records_stored"] += rows
                totals["records_distinct"] += distinct
                totals["missing_records"] += missing
                totals["duplicate_records"] += duplicate
                totals["duplicate_hashes"] += int(c["duplicate_hashes"] or 0)
                totals["lost_records"] += lost_records_count or 0
                totals["extra_records"] += extra_distinct
                totals["unrelated_session_rows"] += int(c["unrelated_rows"] or 0)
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
    doc["audit_gap_records_before_suite"] = {"count": len(gaps_before), "records": gaps_before}
    doc["format_version"] = 2 if current_format else None
    doc["allow_duplicates"] = allow_duplicates
    if allow_duplicates is True:
        doc["duplicate_rule"] = "duplicates allowed (ALLOW_DUPLICATES=1)"
    elif allow_duplicates is False:
        doc["duplicate_rule"] = "a duplicate record fails a planned stop (ALLOW_DUPLICATES=0)"
    else:
        doc["duplicate_rule"] = "not measured (ALLOW_DUPLICATES was not recorded)"
    doc["kill_window_seconds"] = KILL_WINDOW_SECONDS
    doc["kill_end_tolerance_seconds"] = KILL_END_TOLERANCE_SECONDS
    doc["console_audit_loss_measured"] = console_measured_any
    doc["match"] = ("only call records (no ambit.kind) in a wider time window around the window time range whose "
                    "ambit.session.client hash is one of the hashes of the requests this suite dispatched (session "
                    "headers written by the load tool) are counted; rows with any other hash are counted as "
                    "unrelated_session_rows and ignored; missing hashes are dispatched requests without a row "
                    "(only a request with result 0, nothing written to a connection, is counted as not_connected and "
                    "not as lost; a request with result -1, written with no HTTP answer, without a row is counted as "
                    "unanswered_without_record and as lost); duplicate rows are rows of a dispatched hash above one "
                    "per hash; a count is confirmed only after the collector exporter queue and in-flight requests "
                    "are zero and the matched counts stay unchanged for DRAIN_STABLE")
    doc["rule"] = {
        "planned_stops": "a planned stop (delete-pod, rollout, scale) must lose 0 audit records (a request with "
                         "result 0, nothing written to a connection, is not a lost record; a request with result -1, "
                         "written with no HTTP answer, without a record counts as lost in unanswered_without_record) "
                         "and have a confirmed count; a planned stop must give no audit-gap record, except "
                         "collector+clickhouse where store-away records are allowed and counted; a duplicate in a "
                         "planned stop fails when ALLOW_DUPLICATES=0",
        "kills": "a kill (crictl-kill) may lose records only when every lost request, including a request with result "
                 "-1 written with no HTTP answer, was dispatched within 2 s before the container ended (finishedAt "
                 "is whole seconds, so 1 s tolerance applies on both sides: -1 s to +3 s around finishedAt), and "
                 "exactly one audit-gap record for the part, reason unclean-stop, with a range from/to near "
                 "end-3 s/end, covers every lost record",
        "console_records": "a planned console stop needs answered console requests before and after the stop and "
                           "must store one console audit record for every console action the console answered (401); "
                           "a lost console record fails the suite",
        "paths": "every stop needs successful calls on both paths (llm-key and mcp-mask) and no 401 answers",
        "quiet": "the quiet run must send requests, store every record once and have a confirmed count",
        "current_format": "format_version 2 requires every applicable measurement (dispatch times and results, "
                          "matched hashes, audit-gap result, console result, away time); not measured is only for old reports",
    }
    not_measured = []
    if allow_duplicates is None:
        not_measured.append("duplicate policy: not measured (ALLOW_DUPLICATES was not recorded)")
    if not console_measured_any:
        not_measured.append("console records: not measured (no console stop with an answered console load)")
    for s in out_windows:
        if s.get("planned") is False and s.get("kill_recency_measured") is not True:
            not_measured.append(f"kill window of {s['id']}: {s.get('kill_recency_problem') or 'not measured'}")
        if s.get("gap_measured") is not True:
            not_measured.append(f"audit-gap record of {s['id']}: not measured")
        elif s.get("planned") is False and s.get("gap_ok") is True and s.get("gap_covers_lost_records") is None:
            not_measured.append(f"audit-gap coverage of {s['id']}: "
                                f"{s.get('gap_coverage_problem') or 'not measured'}")
    doc["not_measured"] = not_measured
    doc["explanations"] = {
        "console_shutdown_issue_394": (CONSOLE_SHUTDOWN_NOTE_MEASURED if console_measured_any
                                       else CONSOLE_SHUTDOWN_NOTE_NOT_MEASURED),
    }
    write_json(args.out, doc)


# --------------------------------------------------------------------------------------------------------------------
# Upgrade audit: the same block queries and load tool as the restart suite, across an ambit upgrade in test/rollback.sh.

def parse_masking_output(text):
    """ClickHouse count of guard masking records: one row records, distinct call IDs."""
    lines = [x for x in (text or "").strip().splitlines() if x.strip()]
    if not lines:
        raise ValueError("empty guard masking record result")
    cols = lines[-1].strip().split("\t")
    if len(cols) < 2 or not cols[0].isdigit() or not cols[1].isdigit():
        raise ValueError(f"unexpected guard masking record row: {lines[-1]!r}")
    return {"records": int(cols[0]), "distinct_call_ids": int(cols[1])}


def parse_gateway_calls_output(text):
    """Gateway call IDs: block rows hash, call_id, count; a done row marks success."""
    calls = {}
    done = False
    for line in (text or "").splitlines():
        line = line.rstrip("\r\n")
        if not line.strip():
            continue
        cols = line.split("\t")
        kind = cols[0].strip()
        if kind == "block":
            if len(cols) < 4 or not re.fullmatch(r"[0-9a-f]{16}", cols[1].strip()) or not cols[3].strip().isdigit():
                raise ValueError(f"unexpected gateway call row: {line!r}")
            calls.setdefault(cols[1].strip(), []).append((cols[2].strip(), int(cols[3])))
        elif kind == "done":
            done = True
        else:
            raise ValueError(f"unexpected gateway call row: {line!r}")
    if not done:
        raise ValueError("the gateway call result has no done row")
    return calls


def parse_masking_ids_output(text):
    """Guard masking record counts per ambit.call_id: row rows id, count and one done row."""
    counts = {}
    done = False
    for line in (text or "").splitlines():
        line = line.rstrip("\r\n")
        if not line.strip():
            continue
        cols = line.split("\t")
        kind = cols[0].strip()
        if kind == "row":
            if len(cols) < 3 or not cols[1].strip() or not cols[2].strip().isdigit():
                raise ValueError(f"unexpected masking id row: {line!r}")
            counts[cols[1].strip()] = counts.get(cols[1].strip(), 0) + int(cols[2])
        elif kind == "done":
            done = True
        else:
            raise ValueError(f"unexpected masking id row: {line!r}")
    if not done:
        raise ValueError("the masking id result has no done row")
    return counts


UPGRADE_PART_PATHS = {"gateway": ("llm-key", "mcp-mask"), "guard": ("mcp-mask",),
                      "collector": ("llm-key", "mcp-mask"), "console": ("console",),
                      "clickhouse": ("llm-key", "mcp-mask")}
# These two run the image of the release, so every upgrade changes their pod template: an unchanged one was not upgraded.
UPGRADE_MUST_CHANGE = ("guard", "console")
UPGRADE_REQUEST_TIMEOUT_MS = 10000  # the load tool's -timeout in lib-ap9.sh


def read_part_rows(path):
    """Part snapshot TSV rows: time_ms, part, pod, uid, ready, deleting, container starts."""
    parts = {}
    for line in open(path, encoding="utf-8"):
        cols = line.rstrip("\n").split("\t")
        if len(cols) < 7 or not cols[0].isdigit():
            continue
        parts.setdefault(cols[1], []).append({
            "ms": int(cols[0]), "pod": cols[2], "uid": cols[3], "ready": cols[4] == "1",
            "deleting": cols[5] == "1", "starts": cols[6]})
    return parts


def part_of(kind, name, labels):
    """The audited part of a workload, by the labels of its pod template (the same rule as for the pods in lib-ap9.sh)."""
    if labels.get("gateway.networking.k8s.io/gateway-name") == "ambit":
        return "gateway"
    part = {"ambit-guard": "guard", "ambit-otel-collector": "collector", "ambit-console": "console"}.get(labels.get("app.kubernetes.io/name"))
    if part:
        return part
    return "clickhouse" if kind == "StatefulSet" and name == "ambit-clickhouse" else None


def upgrade_template_rows(doc):
    """[(part, kind/name, hash of spec.template)] of `kubectl get deployments,statefulsets,daemonsets -o json`: a changed
    pod template is what makes Kubernetes replace the pods. Only the hash is kept (the artifact is public)."""
    rows = []
    for w in doc["items"]:
        template = w["spec"]["template"]
        kind, name = w["kind"], w["metadata"]["name"]
        part = part_of(kind, name, (template.get("metadata") or {}).get("labels") or {})
        if part:
            canonical = json.dumps(template, sort_keys=True, separators=(",", ":"))
            rows.append((part, f"{kind}/{name}", hashlib.sha256(canonical.encode("utf-8")).hexdigest()))
    return sorted(rows)


def read_part_templates(path):
    """{part: {(kind/name, hash)}} of a file written by upgrade-templates."""
    parts = {}
    for line in open(path, encoding="utf-8"):
        cols = line.rstrip("\n").split("\t")
        if len(cols) == 3:
            parts.setdefault(cols[0], set()).add((cols[1], cols[2]))
    return parts


def part_identity_set(rows):
    return sorted({(r["uid"], r["starts"]) for r in rows})


def compute_part_restarts(before_parts, after_parts, sample_rows):
    """Per part: before/after pod UIDs and container starts, stop/ready times and whether it restarted."""
    out = {}
    samples_by_part = {}
    for r in sample_rows:
        samples_by_part.setdefault(r["part"], []).append(r)
    for part in UPGRADE_PART_PATHS:
        before = before_parts.get(part) or []
        after = after_parts.get(part) or []
        bset, aset = part_identity_set(before), part_identity_set(after)
        restarted = bset != aset
        rows = sorted(samples_by_part.get(part, []), key=lambda r: r["ms"])
        stop_ms = ready_ms = None
        if restarted:
            for r in rows:
                ident = (r["uid"], r["starts"])
                if ident in bset and (not r["ready"] or r["deleting"]):
                    stop_ms = r["ms"] if stop_ms is None else min(stop_ms, r["ms"])
            if stop_ms is None:
                for ms in sorted({r["ms"] for r in rows}):
                    snap = [r for r in rows if r["ms"] == ms]
                    if part_identity_set(snap) != bset:
                        stop_ms = ms
                        break
            if stop_ms is not None:
                for ms in sorted({r["ms"] for r in rows}):
                    if ms < stop_ms:
                        continue
                    snap = [r for r in rows if r["ms"] == ms]
                    ids = {(r["uid"], r["starts"]) for r in snap if r["ready"] and not r["deleting"]}
                    if set(aset).issubset(ids) and not (set(bset) & {(r["uid"], r["starts"]) for r in snap}):
                        ready_ms = ms
                        break
        out[part] = {
            "restarted": restarted,
            "status": "restarted" if restarted else "not restarted in this upgrade",
            "before": [{"pod": r["pod"], "pod_uid": r["uid"], "container_starts": r["starts"]} for r in before],
            "after": [{"pod": r["pod"], "pod_uid": r["uid"], "container_starts": r["starts"]} for r in after],
            "stop_time_ms": stop_ms, "ready_time_ms": ready_ms,
            "stop_time": iso_ms(stop_ms), "ready_time": iso_ms(ready_ms),
        }
    return out


def iso_ms(ms):
    if ms is None:
        return None
    return datetime.datetime.fromtimestamp(ms / 1000, tz=datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + "%03dZ" % (ms % 1000)


def parse_console_actions(text):
    """The host console load file of the upgrade audit: one attempt per line, start TAB end (host milliseconds) TAB
    HTTP code. Only a 401 answer proves that the console had to write a refusal record."""
    actions = []
    codes = {}
    for line in (text or "").splitlines():
        cols = line.strip().split("\t")
        if cols == [""]:
            continue
        if len(cols) != 3 or not cols[0].isdigit() or not cols[1].isdigit():
            raise ValueError(f"unexpected console request line: {line!r}")
        actions.append({"time": int(cols[0]), "end": int(cols[1]), "code": cols[2]})
        codes[cols[2]] = codes.get(cols[2], 0) + 1
    actions.sort(key=lambda a: a["time"])
    return {"sent": len(actions), "answered": sum(1 for a in actions if a["code"] == "401"),
            "statuses": codes, "actions": actions}


def read_clock(path):
    """The measured clock difference: offset_ms (ClickHouse minus host) TAB tolerance_ms."""
    cols = open(path, encoding="utf-8").read().split()
    if len(cols) != 2 or not re.fullmatch(r"-?[0-9]+", cols[0]) or not cols[1].isdigit():
        raise ValueError("the clock difference between the host and ClickHouse was not measured")
    return {"offset_ms": int(cols[0]), "tolerance_ms": int(cols[1])}


def upgrade_console_times_sql(ws, we, pad=0):
    """Query: console refusal record timestamps (milliseconds) and suppressed counts in the padded window."""
    _check_window_times(ws, we)
    pad = _check_pad(pad)
    lo = "toDateTime64('" + ws + "', 9, 'UTC')"
    hi = "toDateTime64('" + we + "', 9, 'UTC')"
    if pad:
        lo += f" - INTERVAL {pad} SECOND"
        hi += f" + INTERVAL {pad} SECOND"
    return ("SELECT 'row', toUnixTimestamp64Milli(Timestamp), toUInt32OrZero(LogAttributes['ambit.refusal.suppressed']) "
            "FROM otel.otel_logs WHERE " + CONSOLE_REFUSAL_WHERE + " AND Timestamp >= " + lo +
            " AND Timestamp <= " + hi + " ORDER BY Timestamp;\nSELECT 'done', 0, 0")


def parse_console_record_rows(text):
    """ClickHouse refusal record timestamps of the console load: row TAB milliseconds TAB suppressed, done row."""
    records = []
    done = False
    for line in (text or "").splitlines():
        line = line.rstrip("\r\n")
        if not line.strip():
            continue
        cols = line.split("\t")
        kind = cols[0].strip()
        if kind == "row":
            if len(cols) < 3 or not cols[1].strip().isdigit() or not cols[2].strip().isdigit():
                raise ValueError(f"unexpected console record row: {line!r}")
            records.append({"time": int(cols[1].strip()), "suppressed": int(cols[2].strip())})
        elif kind == "done":
            done = True
        else:
            raise ValueError(f"unexpected console record row: {line!r}")
    if not done:
        raise ValueError("the console record result has no done row")
    return records


def compute_upgrade_audit(stats_rows, sessions_path, counts_path, matched_path, gaps_path, masking_path,
                          console_actions_path, console_records_path, allow_duplicates, previous_version,
                          candidate_version, started, ended, upgrade_started=None, upgrade_ready=None,
                          path_sessions_path=None, gateway_calls_path=None, masking_ids_path=None,
                          parts_before_path=None, parts_after_path=None, part_samples_path=None,
                          mcp_sessions_path=None, clock_path=None, templates_before_path=None, templates_after_path=None):
    """Build the upgrade_audit object from the raw files. Every applicable measurement is required: a missing file,
    an unconfirmed count, a failed query or a missing dispatch time/result fails the audit with a clear reason."""
    problems = []
    by_path = {}
    calls_sent = calls_skipped = 0
    statuses = {}
    for path, path_file in stats_rows:
        try:
            with open(path_file, encoding="utf-8") as f:
                st = json.load(f)
        except Exception as e:
            problems.append(f"load stats for {path} cannot be read: {e}")
            continue
        offered = int(st.get("offered", 0))
        skipped = int(st.get("skipped", 0) or 0)
        if skipped == 0 and isinstance(st.get("sender"), dict):
            skipped = int(st["sender"].get("skipped", 0) or 0)
        calls_sent += offered
        calls_skipped += skipped
        bp = {"calls_sent": offered, "calls_skipped": skipped,
              "completed": int(st.get("completed", 0)), "errors": int(st.get("errors", 0)), "statuses": {}}
        for k, v in (st.get("statuses") or {}).items():
            bp["statuses"][str(k)] = bp["statuses"].get(str(k), 0) + int(v)
            statuses[str(k)] = statuses.get(str(k), 0) + int(v)
        by_path[path] = bp
    answered = sum(v for k, v in statuses.items() if k not in ("0", "-1"))
    not_answered = sum(v for k, v in statuses.items() if k in ("0", "-1"))
    for path_name in ("llm-key", "mcp-mask"):
        bp = by_path.get(path_name)
        if not bp or bp.get("completed", 0) <= 0:
            problems.append(f"no successful calls on path {path_name} during the upgrade audit")
    # Sessions file: hash, dispatch time, result (HTTP status; 0 = nothing written; -1 = written, no HTTP answer),
    # and 1 when the load tool counted the call as successful (a 200 can carry an MCP error).
    hashes, times, results, succeeded = set(), {}, {}, set()
    hash_errors = []
    time_missing = result_missing = success_missing = 0
    try:
        lines = [x.strip() for x in open(sessions_path, encoding="utf-8") if x.strip()]
    except Exception as e:
        lines = []
        hash_errors.append(f"session hashes file cannot be read: {e}")
    for line in lines:
        parts = line.split()
        h = parts[0]
        if not re.fullmatch(r"[0-9a-f]{16}", h):
            hash_errors.append(f"invalid session hash {h!r}")
            continue
        if h in hashes:
            hash_errors.append(f"session hash {h} appears more than once")
            continue
        hashes.add(h)
        if len(parts) >= 2:
            dt = parse_dispatch_time(parts[1])
            if dt is None:
                time_missing += 1
                hash_errors.append(f"invalid dispatch time {parts[1]!r}")
            else:
                times[h] = dt
        else:
            time_missing += 1
        if len(parts) >= 3:
            try:
                results[h] = int(parts[2])
            except ValueError:
                result_missing += 1
                hash_errors.append(f"invalid request result {parts[2]!r}")
        else:
            result_missing += 1
        if len(parts) >= 4 and parts[3] in ("0", "1"):
            if parts[3] == "1":
                succeeded.add(h)
        else:
            success_missing += 1
    if success_missing:
        problems.append(f"no success result was recorded for {success_missing} upgrade audit request(s)")
    for msg in hash_errors[:3]:
        problems.append("upgrade audit session file: " + msg)
    if time_missing:
        problems.append(f"no dispatch time was recorded for {time_missing} upgrade audit request(s)")
    if result_missing:
        problems.append(f"no request result was recorded for {result_missing} upgrade audit request(s)")
    dispatched_hashes = len(hashes)
    if dispatched_hashes != calls_sent:
        problems.append(f"the upgrade audit session file has {dispatched_hashes} hashes but the load sent {calls_sent} requests")
    results_measured = all(h in results for h in hashes)
    path_by_hash = {}
    path_records = []
    if path_sessions_path:
        try:
            for line in open(path_sessions_path, encoding="utf-8"):
                cols = line.rstrip("\n").split("\t")
                if len(cols) < 4 or not re.fullmatch(r"[0-9a-f]{16}", cols[1]):
                    continue
                path_by_hash[cols[1]] = cols[0]
                dt = parse_dispatch_time(cols[2])
                try:
                    res = int(cols[3])
                except ValueError:
                    res = None
                path_records.append({"path": cols[0], "hash": cols[1], "ms": int(dt.timestamp() * 1000) if dt else None,
                                     "result": res, "ok": len(cols) > 4 and cols[4] == "1"})
            missing_path = sorted(set(hashes) - set(path_by_hash))
            if missing_path:
                problems.append(f"the upgrade audit path sessions file has no path for {len(missing_path)} dispatched request(s)")
        except Exception as e:
            problems.append(f"the upgrade audit path sessions file cannot be read: {e}")
    else:
        problems.append("the upgrade audit path sessions file was not given")
    # Count row from ap9_wait_records.
    c = {"dispatched": None, "matched_rows": None, "matched_distinct": None, "duplicate_rows": None,
         "duplicate_hashes": None, "unrelated_rows": None, "confirmed": False, "exporter_drained": False,
         "query_errors": 0, "metrics_errors": 0}
    try:
        rows = read_tsv(counts_path)
        if rows:
            c = parse_counts_row(rows[0])
        else:
            problems.append("the upgrade audit count row is missing")
    except Exception as e:
        problems.append(f"the upgrade audit count row cannot be read: {e}")
    rows, distinct = c["matched_rows"], c["matched_distinct"]
    count_error = None
    confirmed = bool(c["confirmed"] and not hash_errors and calls_sent > 0)
    if c["confirmed"] and (rows is None or distinct is None):
        count_error = "the count is confirmed but matched_rows or matched_distinct is missing"
        confirmed = False
    if confirmed and c["dispatched"] is not None and c["dispatched"] != dispatched_hashes:
        count_error = f"count query joined {c['dispatched']} dispatched hashes but the load has {dispatched_hashes}"
        confirmed = False
    # Matched hash result.
    matched_set = None
    matched_error = None
    try:
        ms = read_matched_file(matched_path)
        st = ms.get("upgrade") or (next(iter(ms.values())) if ms else None)
        if st is None:
            matched_error = "no matched hash result was recorded"
        elif not st["ok"]:
            matched_error = st["error"]
        else:
            matched_set = st["hashes"]
    except Exception as e:
        matched_error = str(e)
    if matched_error:
        problems.append(f"the upgrade audit matched hash query failed: {matched_error}")
    if confirmed and matched_set is not None and len(set(hashes) - matched_set) != dispatched_hashes - distinct:
        count_error = (f"the matched hash set gives {len(set(hashes) - matched_set)} missing hashes but the counts give "
                       f"{dispatched_hashes - distinct}")
        confirmed = False
    if not confirmed:
        extra = f", count_error={count_error}" if count_error else ""
        problems.append(f"the upgrade audit record count was not confirmed (query_errors={c['query_errors']}, "
                        f"metrics_errors={c['metrics_errors']}, exporter_drained={c['exporter_drained']}, "
                        f"rows={rows}, distinct={distinct}{extra})")
    duplicate = missing = lost_records = not_connected_requests = not_connected_without_record = None
    unanswered_requests = unanswered_without_record = missing_hashes = None
    if confirmed and rows is not None and distinct is not None:
        duplicate = rows - distinct
        missing = dispatched_hashes - distinct
        missing_hashes = sorted(set(hashes) - matched_set) if matched_set is not None else None
        not_connected_requests = (sum(1 for h in hashes if results.get(h) == 0) if results_measured else None)
        unanswered_requests = (sum(1 for h in hashes if results.get(h) == -1) if results_measured else None)
        if missing_hashes is not None and results_measured:
            not_connected_without_record = sum(1 for h in missing_hashes if results.get(h) == 0)
            unanswered_without_record = sum(1 for h in missing_hashes if results.get(h) == -1)
            lost_records = missing - not_connected_without_record
        elif missing_hashes is not None:
            lost_records = missing
    allow = parse_allow_duplicates(allow_duplicates)
    if allow is None:
        problems.append("ALLOW_DUPLICATES was not recorded")
    duplicate_ok = None
    if duplicate is not None:
        if duplicate > 0 and allow is False:
            duplicate_ok = False
            problems.append(f"{duplicate} duplicate audit record(s) during the upgrade with ALLOW_DUPLICATES=0")
        else:
            duplicate_ok = True
    # Audit-gap records overlapping the upgrade window: any reason other than store-away fails.
    audit_gap_records = []
    store_away = 0
    gap_ok = None
    gap_problem = ""
    try:
        gs = read_gaps_file(gaps_path)
        gst = gs.get("upgrade") or (next(iter(gs.values())) if gs else None)
        if gst is None:
            gap_problem = "no audit-gap query result was recorded"
            problems.append("the upgrade audit audit-gap query did not run")
        elif not gst["ok"]:
            gap_problem = f"the audit-gap query failed: {gst['error']}"
            problems.append("the upgrade audit " + gap_problem)
        else:
            audit_gap_records = gst["gaps"]
            bad = [g for g in audit_gap_records if g.get("reason") != "store-away"]
            store_away = sum(1 for g in audit_gap_records if g.get("reason") == "store-away")
            gap_ok = len(bad) == 0
            if bad:
                desc = "; ".join(f"part={g.get('part')} reason={g.get('reason')} from={g.get('from')} to={g.get('to')}" for g in bad[:4])
                gap_problem = "audit-gap record(s) during the upgrade: " + desc
                problems.append(gap_problem)
    except Exception as e:
        gap_problem = str(e)
        problems.append("the upgrade audit audit-gap result cannot be read: " + str(e))
    # Guard: match each successful MCP call by its gateway ambit.call_id to a masking record with the
    # same ambit.call_id. Another call's record cannot cover a lost one; an empty call ID fails.
    mcp_ok = sorted(h for h in succeeded if path_by_hash.get(h) == "mcp-mask")
    # A cut call (-1) that reached the gateway may or may not have reached the guard.
    mcp_cut = sorted(h for h in hashes if path_by_hash.get(h) == "mcp-mask" and results.get(h) == -1)
    guard = {"not_verified": [], "expected": len(mcp_ok), "stored_records": None, "stored_distinct": None,
             "duplicate_records": 0, "duplicate_call_ids": [], "lost": 0, "lost_calls": [],
             "extra_masking_ids": 0, "duplicate_ok": None, "reason": ""}
    gw_calls, mask_ids = None, None
    try:
        gw_calls = parse_gateway_calls_output(open(gateway_calls_path, encoding="utf-8").read()) if gateway_calls_path else {}
    except Exception as e:
        problems.append(f"the gateway call ID result cannot be read: {e}")
        guard["reason"] = "the gateway call ID result cannot be read"
    try:
        mask_ids = parse_masking_ids_output(open(masking_ids_path, encoding="utf-8").read()) if masking_ids_path else {}
    except Exception as e:
        problems.append(f"the guard masking ID result cannot be read: {e}")
        guard["reason"] = (guard["reason"] + "; " if guard["reason"] else "") + "the guard masking ID result cannot be read"
    if gw_calls is not None and mask_ids is not None:
        guard["stored_records"] = sum(mask_ids.values())
        guard["stored_distinct"] = len(mask_ids)
        matched_ids = set()
        for h in mcp_ok:
            entries = gw_calls.get(h) or []
            cids = [cid for cid, n in entries if n > 0]
            reason = ""
            if not cids:
                reason = "no gateway record/call_id"
            elif "" in cids:
                reason = "empty ambit.call_id"
            elif len(set(cids)) != 1:
                reason = "more than one gateway ambit.call_id"
            cid = cids[0] if len(cids) == 1 else ""
            if not reason:
                n = mask_ids.get(cid, 0)
                if n == 0:
                    reason = f"no masking record for call ID {cid}"
                else:
                    matched_ids.add(cid)
                    if n > 1:
                        guard["duplicate_records"] += n - 1
                        guard["duplicate_call_ids"].append(cid)
            if reason:
                guard["lost"] += 1
                guard["lost_calls"].append({"part": "guard", "hash": h, "path": "mcp-mask",
                                            "time": iso_ms(int(times[h].timestamp() * 1000)) if times.get(h) else None,
                                            "time_ms": int(times[h].timestamp() * 1000) if times.get(h) else None,
                                            "reason": reason, "call_id": cid or None})
        for h in mcp_cut:
            cids = {cid for cid, n in gw_calls.get(h) or [] if n > 0 and cid}
            if not cids:
                continue
            if cids & set(mask_ids):
                matched_ids |= cids
            else:
                ms = int(times[h].timestamp() * 1000) if times.get(h) else None
                guard["not_verified"].append({"hash": h, "time": iso_ms(ms), "time_ms": ms,
                                              "call_id": ", ".join(sorted(cids))})
        guard["extra_masking_ids"] = len(set(mask_ids) - matched_ids)
        if guard["lost"] > 0:
            why = "; ".join(f"{c['hash']}: {c['reason']}" for c in guard["lost_calls"][:4])
            problems.append(f"{guard['lost']} guard audit record(s) lost during the upgrade "
                            f"(expected {len(mcp_ok)} masking records matched by ambit.call_id, matched {len(matched_ids)}; {why})")
        allow_for_guard = parse_allow_duplicates(allow_duplicates)
        if guard["duplicate_records"] > 0 and allow_for_guard is False:
            guard["duplicate_ok"] = False
            problems.append(f"{guard['duplicate_records']} guard duplicate audit record(s) during the upgrade with ALLOW_DUPLICATES=0")
        elif allow_for_guard is not None:
            guard["duplicate_ok"] = True
    else:
        guard["lost"] = None
    # Console's own records: a refusal record cannot carry a mark of its request (the route pattern is fixed and the
    # source address is the gateway's), so a record belongs to the request whose time span contains it. The span is
    # widened only by the measured clock tolerance; spans that then overlap make the result ambiguous.
    console = {"actions_sent": None, "answered": None, "stored": None, "suppressed": None,
               "lost": None, "extra": None, "duplicate_records": None, "mode": "matched by request time", "clock": None,
               "requests": [], "not_answered": [], "left_over": [], "lost_calls": []}
    console_action_list = []
    try:
        with open(console_actions_path, encoding="utf-8") as f:
            ca = parse_console_actions(f.read())
        acts = ca["actions"]
        console_action_list = acts
        console["actions_sent"] = ca["sent"]
        console["answered"] = ca["answered"]
        console["not_answered"] = [{"time": a["time"], "code": a["code"]} for a in acts if a["code"] != "401"]
        if ca["answered"] <= 0:
            problems.append("no console request was answered during the upgrade audit")
        with open(console_records_path, encoding="utf-8") as f:
            cr = parse_console_record_rows(f.read())
        # Rows equal in every column are one record delivered twice (delivery is at least once, like the gateway
        # duplicates allowed by default): count them once, so a duplicate is not left over as an extra record.
        seen_rows, unique = set(), []
        for r in cr:
            key = tuple(sorted(r.items()))
            if key not in seen_rows:
                seen_rows.add(key)
                unique.append(r)
        console["duplicate_records"] = len(cr) - len(unique)
        if console["duplicate_records"] > 0 and parse_allow_duplicates(allow_duplicates) is False:
            problems.append(f"{console['duplicate_records']} console duplicate audit record(s) during the upgrade with ALLOW_DUPLICATES=0")
        cr = unique
        console["stored"] = len(cr)
        console["suppressed"] = sum(r["suppressed"] for r in cr)
        clock = console["clock"] = read_clock(clock_path)
        tol = clock["tolerance_ms"]
        if any(b["time"] - tol <= a["end"] + tol for a, b in zip(acts, acts[1:])):
            raise ValueError(f"not measured: console requests are closer together than the clock tolerance "
                             f"of {tol} ms allows")
        owned = [0] * len(acts)
        for rec in cr:
            t = rec["time"] - clock["offset_ms"]
            i = next((i for i, a in enumerate(acts) if a["time"] - tol <= t <= a["end"] + tol), None)
            if i is None:
                console["left_over"].append(t)
            else:
                owned[i] += 1
        lost, extra = 0, len(console["left_over"])
        for a, n in zip(acts, owned):
            if a["code"] == "401" and n == 0:
                lost += 1
                console["lost_calls"].append({"part": "console", "path": "console", "time_ms": a["time"],
                                              "time": iso_ms(a["time"]), "reason": "no refusal record for this request"})
            extra += max(n - 1, 0)
            console["requests"].append({"time": a["time"], "end": a["end"], "code": a["code"], "records": n})
        console["lost"] = lost
        console["extra"] = extra
        if console["suppressed"] > 0:
            problems.append(f"the console load suppressed {console['suppressed']} refusals during the upgrade")
        if lost > 0:
            problems.append(f"{lost} console audit record(s) lost during the upgrade "
                            f"({len(acts)} requests, {len(cr)} records)")
        if extra > 0:
            problems.append(f"{extra} console audit record(s) with no request of their own during the upgrade "
                            f"(left over: {len(console['left_over'])})")
    except Exception as e:
        problems.append(f"the console record result cannot be read: {e}")
    # Point 2: part snapshots (before/after pod UID and container starts), stop/ready times and load phases.
    parts_out = {}
    part_restarts = {}
    try:
        if not (parts_before_path and parts_after_path and part_samples_path):
            raise ValueError("part snapshots were not given")
        before_p = read_part_rows(parts_before_path)
        after_p = read_part_rows(parts_after_path)
        sample_rows = []
        for path in [part_samples_path]:
            for line in open(path, encoding="utf-8"):
                cols = line.rstrip("\n").split("\t")
                if len(cols) >= 7 and cols[0].isdigit():
                    sample_rows.append({"ms": int(cols[0]), "part": cols[1], "pod": cols[2], "uid": cols[3],
                                        "ready": cols[4] == "1", "deleting": cols[5] == "1", "starts": cols[6]})
        part_restarts = compute_part_restarts(before_p, after_p, sample_rows)
    except Exception as e:
        problems.append(f"the upgrade audit part snapshots cannot be read: {e}")
    templates = []
    for path in (templates_before_path, templates_after_path):
        try:
            templates.append(read_part_templates(path) if path else {})
        except OSError as e:
            problems.append(f"the upgrade audit pod templates cannot be read: {e}")
            templates.append({})
    if calls_skipped > 0:
        problems.append(f"{calls_skipped} skipped request(s) during the upgrade audit (limit 0)")
    if part_restarts:
        for part, pr in part_restarts.items():
            pr["phases"] = {}
            pr["measured"] = True
            missing_at = [w for w in ("before", "after") if not pr[w]]
            old, new = (t.get(part) for t in templates)
            # A part with a changed pod template must restart; with the same template it must not. None: not known.
            changed = pr["pod_template_changed"] = old != new if old and new else None
            was, now = ({(p["pod_uid"], p["container_starts"]) for p in pr[w]} for w in ("before", "after"))
            if missing_at:
                pr["measured"] = False
                problems.append(f"not measured: part {part} was not found {' and '.join(missing_at)} the upgrade")
            elif changed is None:
                pr["measured"] = False
                problems.append(f"not measured: part {part}: its pod template was not read before and after the upgrade")
            elif changed and not pr["restarted"]:
                pr["measured"] = False
                problems.append(f"not measured: part {part} did not restart in this upgrade, although its pod template changed")
            elif not changed and part in UPGRADE_MUST_CHANGE:
                pr["measured"] = False
                problems.append(f"not measured: part {part}: its pod template did not change, so it still runs the previous release")
            elif not changed and was != now and (was <= now or now <= was):  # pods added or removed, none replaced
                pr["measured"], pr["restarted"], pr["status"] = False, False, "not restarted in this upgrade"
                problems.append(f"not measured: part {part} had {len(was)} pod(s) before the upgrade and {len(now)} after it, "
                                "although its pod template did not change")
            elif not changed and pr["restarted"]:
                pr["measured"] = False
                problems.append(f"not measured: part {part} restarted, although its pod template did not change")
            elif not all(r["ready"] for r in after_p[part]):  # a first crash at this moment keeps the old start time
                pr["measured"] = False
                problems.append(f"not measured: part {part} was not ready when it was read after the upgrade")
            elif not pr["restarted"]:
                pr["status"] = "not restarted: its pod template did not change"
            if pr["restarted"]:
                if pr["stop_time_ms"] is None or pr["ready_time_ms"] is None:
                    pr["measured"] = False
                    problems.append(f"not measured: part {part} restarted but its stop/ready time was not recorded")
                else:
                    stop_ms, ready_ms = pr["stop_time_ms"], pr["ready_time_ms"]
                    for path_name in UPGRADE_PART_PATHS[part]:
                        if path_name == "console":
                            # A replaced console cannot answer during its replacement: any attempt counts there.
                            ok_times = [a["time"] for a in console_action_list if a["code"] == "401"]
                            during_times = [a["time"] for a in console_action_list]
                        else:
                            ok_times = during_times = [r["ms"] for r in path_records
                                                       if r["path"] == path_name and r["ok"] and r["ms"] is not None]
                        ph = {"before": sum(1 for t in ok_times if t < stop_ms),
                              "during": sum(1 for t in during_times if stop_ms <= t <= ready_ms),
                              "after": sum(1 for t in ok_times if t > ready_ms)}
                        pr["phases"][path_name] = ph
                        for phase in ("before", "during", "after"):
                            if ph[phase] == 0:
                                pr["measured"] = False
                                what = "attempted" if path_name == "console" and phase == "during" else "successful"
                                problems.append(f"not measured: part {part} restarted ({iso_ms(stop_ms)} to {iso_ms(ready_ms)}) "
                                                f"has no {what} {path_name} call {phase} its restart")
            parts_out[part] = pr
    # A cut call that falls into a guard restart cannot be excused.
    g = parts_out.get("guard") or {}
    if g.get("restarted") and g.get("stop_time_ms") is not None:
        hit = [c for c in guard["not_verified"] if c["time_ms"] is not None
               and c["time_ms"] + UPGRADE_REQUEST_TIMEOUT_MS >= g["stop_time_ms"]
               and (g["ready_time_ms"] is None or c["time_ms"] <= g["ready_time_ms"])]
        if hit:
            problems.append(f"{len(hit)} MCP call(s) cut during the guard restart are not verified "
                            f"({', '.join(c['hash'] for c in hit[:4])})")
    # Point 6: every lost record names its part, path, dispatch time and the part that restarted at that time.
    gateway_lost = []
    if missing_hashes is not None and results_measured:
        for h in sorted(missing_hashes):
            if results.get(h) == 0:
                continue
            ms = int(times[h].timestamp() * 1000) if h in times else None
            gateway_lost.append({"part": "gateway", "hash": h, "path": path_by_hash.get(h),
                                 "time_ms": ms, "time": iso_ms(ms),
                                 "result": results.get(h)})
    def restarted_at(ms):
        if ms is None or not parts_out:
            return None
        names = []
        for p, pr in parts_out.items():
            stop, ready = pr.get("stop_time_ms"), pr.get("ready_time_ms")
            if pr.get("restarted") and stop is not None and stop <= ms and (ready is None or ms <= ready):
                names.append(p if ready is not None else p + " (ready time unknown)")
        return ", ".join(names) if names else None
    for entry in gateway_lost + (guard.get("lost_calls") or []) + (console.get("lost_calls") or []):
        entry["restarted_part"] = restarted_at(entry.get("time_ms"))
    lost_records_list = gateway_lost + (guard.get("lost_calls") or []) + (console.get("lost_calls") or [])
    # MCP sessions opened during the upgrade audit (each new session with its time).
    mcp_sessions = []
    try:
        with open(mcp_sessions_path, encoding="utf-8") as f:
            for line in f:
                cols = line.rstrip("\n").split("\t")
                if cols and cols[0].isdigit():
                    mcp_sessions.append({"time_ms": int(cols[0]), "time": iso_ms(int(cols[0]))})
    except Exception as e:
        if mcp_sessions_path:
            problems.append(f"the MCP session times cannot be read: {e}")
    lost_by_part = {"gateway": lost_records, "guard": guard["lost"], "console": console["lost"]}
    if lost_records:
        problems.append(f"{lost_records} gateway audit record(s) lost during the upgrade")
    if duplicate_ok is True and guard.get("duplicate_ok") is False:
        duplicate_ok = False
    if allow is True:
        duplicate_rule = "duplicates allowed (ALLOW_DUPLICATES=1)"
    elif allow is False:
        duplicate_rule = "a duplicate record fails the upgrade audit (ALLOW_DUPLICATES=0)"
    else:
        duplicate_rule = "not measured (ALLOW_DUPLICATES was not recorded)"
    ok = len(problems) == 0
    return {
        "measured": True,
        "pass": ok,
        "reason": "" if ok else "; ".join(problems),
        "problems": problems,
        "previous_version": previous_version,
        "candidate_version": candidate_version,
        "started": started,
        "ended": ended,
        "upgrade_started": upgrade_started,
        "upgrade_ready": upgrade_ready,
        "calls_sent": calls_sent,
        "calls_skipped": calls_skipped,
        "answered": answered,
        "not_answered": not_answered,
        "statuses": dict(sorted(statuses.items(), key=lambda kv: int(kv[0]) if kv[0].isdigit() else 999)),
        "by_path": by_path,
        "dispatched_session_hashes": dispatched_hashes,
        "records_stored": rows,
        "records_distinct": distinct,
        "missing_records": missing,
        "lost_records": lost_records,
        "not_connected_requests": not_connected_requests,
        "not_connected_without_record": not_connected_without_record,
        "unanswered_requests": unanswered_requests,
        "unanswered_without_record": unanswered_without_record,
        "duplicate_records": duplicate,
        "duplicate_hashes": c["duplicate_hashes"],
        "allow_duplicates": allow,
        "duplicate_rule": duplicate_rule,
        "duplicate_ok": duplicate_ok,
        "count_confirmed": confirmed,
        "count_error": count_error,
        "query_errors": c["query_errors"],
        "metrics_errors": c["metrics_errors"],
        "exporter_drained": c["exporter_drained"],
        "lost_by_part": lost_by_part,
        "not_restarted": [p for p, pr in parts_out.items() if not pr["restarted"] and pr["before"] and pr["after"]],
        "parts": {
            "gateway": {**parts_out.get("gateway", {}), "lost": lost_records, "records_stored": rows,
                        "records_distinct": distinct, "lost_calls": gateway_lost},
            "guard": {**parts_out.get("guard", {}), **guard},
            "console": {**parts_out.get("console", {}), **console},
            "collector": parts_out.get("collector", {}),
            "clickhouse": parts_out.get("clickhouse", {}),
        },
        "mcp_sessions": mcp_sessions,
        "lost_records_list": lost_records_list,
        "skipped_limit": 0,
        "audit_gap_records": audit_gap_records,
        "audit_gap_ok": gap_ok,
        "audit_gap_problem": gap_problem,
        "store_away_gap_records": store_away,
    }


def cmd_upgrade_gateway_calls_sql(args):
    try:
        print(upgrade_gateway_calls_sql(read_dispatched(args.dispatched), args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_upgrade_masking_ids_sql(args):
    try:
        print(upgrade_masking_ids_sql(args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_upgrade_console_times_sql(args):
    try:
        print(upgrade_console_times_sql(args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_upgrade_templates(args):
    """kubectl's workload list on stdin -> the template file. Fails and writes nothing when the input is not that list."""
    try:
        rows = upgrade_template_rows(json.load(sys.stdin))
    except Exception as e:
        print(f"the workload list cannot be read: {e}", file=sys.stderr)
        sys.exit(2)
    with open(args.out, "w", encoding="utf-8") as f:
        f.writelines("\t".join(r) + "\n" for r in rows)


def cmd_upgrade_audit(args):
    if args.not_measured is not None:
        doc = {"measured": False, "pass": False,
               "reason": "not measured: " + args.not_measured,
               "previous_version": args.previous_version, "candidate_version": args.candidate_version,
               "started": args.started, "ended": args.ended}
        write_json(args.out, doc)
        return
    stats_rows = []
    manifest_dir = os.path.dirname(os.path.abspath(args.stats)) if args.stats else ""
    for cols in read_tsv(args.stats):
        if len(cols) >= 2:
            stats_rows.append((cols[0], resolve_path(cols[1], manifest_dir)))
    doc = compute_upgrade_audit(stats_rows, args.sessions, args.counts, args.matched, args.gaps,
                                args.masking, args.console_actions, args.console_records,
                                args.allow_duplicates, args.previous_version, args.candidate_version,
                                args.started, args.ended, args.upgrade_started, args.upgrade_ready,
                                args.path_sessions, args.gateway_calls, args.masking_ids,
                                args.parts_before, args.parts_after, args.part_samples, args.mcp_sessions, args.clock,
                                args.templates_before, args.templates_after)
    if args.claim_failed:
        doc["measured"] = False
        doc["pass"] = False
        doc["reason"] = "not measured: " + args.claim_failed + (("; " + doc["reason"]) if doc.get("reason") else "")
        doc["claim_failed"] = args.claim_failed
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
        if ok_s == "true":
            result = "passed"
        elif ok_s == "false":
            result = "failed"
        elif ok_s in ("skipped", "inconclusive"):
            result = ok_s
        else:
            raise SystemExit(f"rollback checks: result must be true, false, skipped or inconclusive, got {ok_s!r}")
        ok = result == "passed"
        checks.append({"phase": phase, "check": check, "passed": ok, "result": result, "detail": detail})
        seen.setdefault(phase, set()).add(check)
        phases.setdefault(phase, {"passed": True, "failed_checks": [], "skipped_checks": [],
                                  "inconclusive_checks": []})
        if not ok:
            phases[phase]["passed"] = False
            if result == "failed":
                phases[phase]["failed_checks"].append(check)
            elif result == "skipped":
                phases[phase]["skipped_checks"].append(check)
            else:
                phases[phase]["inconclusive_checks"].append(check)
    extra_doc = {}
    if args.extra:
        with open(args.extra, encoding="utf-8") as f:
            extra_doc = json.load(f)
    problems = []
    for phase in ROLLBACK_REQUIRED_CHECKS:
        if phase not in phases:
            problems.append(f"phase {phase} did not run")
            continue
        missing = [c for c in ROLLBACK_REQUIRED_CHECKS[phase] if c not in seen.get(phase, set())]
        if missing:
            problems.append(f"{phase}: missing check(s) " + ", ".join(missing))
    for phase, p in phases.items():
        if p["failed_checks"]:
            problems.append(f"{phase}: " + ", ".join(p["failed_checks"]))
        if p["skipped_checks"]:
            problems.append(f"{phase} skipped: " + ", ".join(p["skipped_checks"]))
        if p["inconclusive_checks"]:
            problems.append(f"{phase} inconclusive: " + ", ".join(p["inconclusive_checks"]))
    # The upgrade audit of a new report: measured false or failed fails the suite with its clear reason. Old reports
    # have no upgrade_audit field; their reading side says "not measured".
    ua = extra_doc.get("upgrade_audit")
    if isinstance(ua, dict):
        if ua.get("measured") is not True:
            problems.append("upgrade_audit: " + str(ua.get("reason") or "not measured"))
        elif ua.get("pass") is not True:
            problems.append("upgrade_audit: " + str(ua.get("reason") or "the upgrade audit failed"))
    ok = len(problems) == 0
    doc = dict(meta)
    doc["suite"] = "rollback"
    doc["pass"] = ok
    doc["reason"] = "" if ok else "; ".join(problems)
    doc["phases"] = phases
    doc["checks"] = checks
    if extra_doc:
        doc.update(extra_doc)
    # Only a completed check that found a specific incompatibility is a one-way change; a skipped rollback or an
    # inconclusive check (for example a temporary ClickHouse query failure) is not.
    specific = [c for c in checks if c["passed"] is False and c["result"] == "failed" and c["check"] in ONE_WAY_CHECKS]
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
        after_map.setdefault(key(e), set()).update(e.get("fields", []))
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

def mcp_response_ok(text, expected_id=None):
    """True when text (plain JSON or SSE data lines) is a complete JSON-RPC 2.0 response for expected_id with a tool
    result object whose content is a non-empty list and whose isError is not true, and no JSON-RPC error. Returns
    (ok, detail). A wrong ID, a null result or a truncated body does not pass."""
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
    seen_ids = []
    for obj in candidates:
        if not isinstance(obj, dict):
            continue
        if obj.get("jsonrpc") != "2.0":
            last_reason = "not a JSON-RPC 2.0 response"
            continue
        if expected_id is not None and obj.get("id") != expected_id:
            seen_ids.append(obj.get("id"))
            last_reason = "response id %r does not match request id %r" % (obj.get("id"), expected_id)
            continue
        if "error" in obj and obj.get("error") is not None:
            e = obj["error"]
            msg = e.get("message") if isinstance(e, dict) else e
            return False, "JSON-RPC error: %s" % str(msg)[:200]
        if "result" in obj:
            r = obj["result"]
            if r is None:
                last_reason = "tool result is null"
                continue
            if not isinstance(r, dict):
                last_reason = "tool result is not an object"
                continue
            content = r.get("content")
            if not isinstance(content, list) or not content or not all(
                    isinstance(item, dict) and isinstance(item.get("type"), str) for item in content):
                last_reason = "incomplete tool result: content is not a non-empty list of typed items"
                continue
            if r.get("isError") is True:
                txt = ""
                if content and isinstance(content[0], dict):
                    txt = str(content[0].get("text", ""))
                return False, "tool result isError: %s" % txt[:200]
            return True, "result"
    if seen_ids and expected_id is not None and all(i != expected_id for i in seen_ids):
        return False, "response id %r does not match request id %r" % (seen_ids[0], expected_id)
    return False, last_reason


def cmd_mcp_check(args):
    try:
        text = open(args.file, encoding="utf-8", errors="replace").read()
    except OSError as e:
        print("cannot read %s: %s" % (args.file, e))
        sys.exit(1)
    ok, detail = mcp_response_ok(text, args.id)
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

def strip_schema_docs(node):
    """Copy of an OpenAPI schema node without the documentation text fields (description). Only a schema node's own
    `description` is dropped: the map under `properties` keeps a property named `description` (its schema is
    stripped only of that schema's own documentation text), so a type change under properties.description stays."""
    if not isinstance(node, dict):
        return node
    out = {}
    for k, v in node.items():
        if k == "description":
            continue
        if k == "properties" and isinstance(v, dict):
            out[k] = {name: strip_schema_docs(sub) if isinstance(sub, dict) else sub for name, sub in v.items()}
        elif k in ("items", "additionalProperties", "not") and isinstance(v, dict):
            out[k] = strip_schema_docs(v)
        elif k in ("allOf", "anyOf", "oneOf") and isinstance(v, list):
            out[k] = [strip_schema_docs(sub) if isinstance(sub, dict) else sub for sub in v]
        else:
            out[k] = v
    return out


def strip_crd_docs(spec):
    """Copy of a CRD spec with documentation texts removed only from its schema nodes (the 0.9.0 ToolHive CRD change
    is descriptions only; property names and types are kept, including a property named description)."""
    out = json.loads(json.dumps(spec))
    for version in out.get("versions") or []:
        schema = version.get("schema") if isinstance(version, dict) else None
        if isinstance(schema, dict) and isinstance(schema.get("openAPIV3Schema"), dict):
            schema["openAPIV3Schema"] = strip_schema_docs(schema["openAPIV3Schema"])
    validation = out.get("validation")
    if isinstance(validation, dict) and isinstance(validation.get("openAPIV3Schema"), dict):
        validation["openAPIV3Schema"] = strip_schema_docs(validation["openAPIV3Schema"])
    return out


def crds_snapshot():
    p = subprocess.run(["kubectl", "get", "crd", "-o", "json"], capture_output=True, text=True, timeout=60)
    if p.returncode != 0:
        raise RuntimeError((p.stderr or "kubectl get crd failed").strip()[:200])
    doc = json.loads(p.stdout)
    crds = {}
    for item in doc.get("items", []):
        name = (item.get("metadata") or {}).get("name", "")
        if not name:
            continue
        spec = item.get("spec") or {}
        raw = json.dumps(spec, sort_keys=True, separators=(",", ":")).encode()
        stripped = strip_crd_docs(spec)
        struct = json.dumps(stripped, sort_keys=True, separators=(",", ":")).encode()
        crds[name] = {"spec_sha256": hashlib.sha256(raw).hexdigest(),
                      "structure_sha256": hashlib.sha256(struct).hexdigest(),
                      "structure": stripped}
    return {"crds": crds}


def crd_entry(v):
    if isinstance(v, dict):
        return v.get("spec_sha256", ""), v.get("structure_sha256", ""), v.get("structure")
    return v, v, None  # old fixture format: one hash for both


def rule_parts(rule):
    """Split a CEL rule on its top-level "||", outside quotes and brackets. [] when it has a top-level "?" (a ? b : c)."""
    out, depth, quote, cur, i = [], 0, None, "", 0
    while i < len(rule):
        c = rule[i]
        if quote:
            cur += c
            if c == "\\" and i + 1 < len(rule):
                cur += rule[i + 1]; i += 1
            elif c == quote:
                quote = None
        elif c in "'\"":
            quote = c; cur += c
        elif c in "([{":
            depth += 1; cur += c
        elif c in ")]}":
            depth -= 1; cur += c
        elif depth == 0 and c == "?":
            return []
        elif depth == 0 and rule.startswith("||", i):
            out.append(cur.strip()); cur = ""; i += 1
        else:
            cur += c
        i += 1
    return out + [cur.strip()]


def rule_ignores_old_objects(rule, old, new):
    """True when the rule passes for every object that has no new field: one part is exactly !has(self.a.b), b is a new
    optional field without a default, and each parent is required or has its own part !has(self.a)."""
    parts = rule_parts(rule)
    for part in parts:
        m = re.fullmatch(r"!has\(self((?:\.[A-Za-z_][A-Za-z0-9_]*)+)\)", part)
        if not m:
            continue
        names, o, n, ok = m[1][1:].split("."), old, new, True
        for depth, name in enumerate(names[:-1], 1):
            guarded = "!has(self." + ".".join(names[:depth]) + ")" in parts
            if name not in (o.get("properties") or {}) or not (guarded or name in (o.get("required") or [])):
                ok = False; break
            o, n = o["properties"][name], (n.get("properties") or {}).get(name, {})
        last = names[-1]
        field = (n.get("properties") or {}).get(last)
        if ok and field is not None and last not in (o.get("properties") or {}) \
                and last not in (n.get("required") or []) and "default" not in field:
            return True
    return False


def drop_new_rules(old, new):
    """Return new without the added validation rules that cannot refuse an object of the old schema."""
    if isinstance(old, dict) and isinstance(new, dict):
        out = {}
        for k, v in new.items():
            if k == "x-kubernetes-validations" and isinstance(v, list):
                had = old.get(k) or []
                kept = [x for x in v if x in had or not rule_ignores_old_objects(x.get("rule", ""), old, new)]
                if kept or k in old:
                    out[k] = kept
            else:
                out[k] = drop_new_rules(old[k], v) if k in old else v
        return out
    if isinstance(old, list) and isinstance(new, list) and len(old) == len(new):
        return [drop_new_rules(a, b) for a, b in zip(old, new)]
    return new


def structure_additions(before, after, path=""):
    """Return (added_optional_field_paths, problem) for two stripped CRD specs.

    The only structural change accepted is an added optional property in a schema's `properties` map, together with
    added validation rules that cannot refuse an object of the old schema (drop_new_rules removes those before the
    comparison). A removed field, a new required field, a changed type, a changed or removed old validation rule or
    any other added or removed schema entry is refused with a one-line reason. Documentation texts are already
    stripped from both specs."""
    if before == after:
        return [], None
    if isinstance(before, dict) and isinstance(after, dict):
        for key in sorted(set(before) - set(after)):
            where = f"{path}/{key}" if path else key
            return [], f"{where} was removed"
        for key in sorted(set(after) - set(before)):
            where = f"{path}/{key}" if path else key
            return [], f"{where} was added"
        added = []
        for key in sorted(before):
            here = f"{path}/{key}" if path else key
            if key == "properties" and isinstance(before[key], dict) and isinstance(after[key], dict):
                old_props, new_props = before[key], after[key]
                for name in sorted(set(old_props) - set(new_props)):
                    return [], f"{here}/{name} was removed"
                required = after.get("required") if isinstance(after.get("required"), list) else []
                for name in sorted(set(new_props) - set(old_props)):
                    if name in required:
                        return [], f"{here}/{name} is a new required field"
                    added.append(f"{here}/{name}")
                for name in sorted(set(old_props) & set(new_props)):
                    sub_added, problem = structure_additions(old_props[name], new_props[name], f"{here}/{name}")
                    if problem:
                        return [], problem
                    added.extend(sub_added)
                continue
            sub_added, problem = structure_additions(before[key], after[key], here)
            if problem:
                return [], problem
            added.extend(sub_added)
        return added, None
    if isinstance(before, list) and isinstance(after, list):
        if len(before) != len(after):
            return [], f"{path} changed (list length {len(before)} -> {len(after)})"
        added = []
        for i, (a, b) in enumerate(zip(before, after)):
            sub_added, problem = structure_additions(a, b, f"{path}[{i}]")
            if problem:
                return [], problem
            added.extend(sub_added)
        return added, None
    return [], f"{path} changed type or value"


def crds_check(before, after, expected=None):
    """Compare two CRD snapshots. Both must be valid, non-empty snapshots (a failed or missing snapshot is never an
    empty baseline that accepts a populated cluster). BOTH snapshots must contain the expected CRDs (when given:
    the CRD names of the previous release's dependency CRDs and ambit-crds chart). A CRD is compatible when it is
    present and its structure (without schema documentation texts) is unchanged."""
    errors = []

    def validate(doc, label):
        if not isinstance(doc, dict):
            errors.append(f"{label} snapshot is not a JSON object")
            return {}
        if doc.get("error"):
            errors.append(f"{label} snapshot failed: {doc['error']}")
        crds = doc.get("crds")
        if not isinstance(crds, dict) or not crds:
            errors.append(f"{label} snapshot has no CRDs")
            return {}
        for name, v in crds.items():
            if isinstance(v, dict):
                if not (isinstance(v.get("spec_sha256"), str) and v.get("spec_sha256") and
                        isinstance(v.get("structure_sha256"), str) and v.get("structure_sha256")):
                    errors.append(f"{label} snapshot CRD {name} has no hashes")
                if "structure" in v and not isinstance(v.get("structure"), dict):
                    errors.append(f"{label} snapshot CRD {name} has an invalid structure")
            elif not (isinstance(v, str) and v):
                errors.append(f"{label} snapshot CRD {name} has an invalid entry")
        return crds

    b = validate(before, "previous")
    a = validate(after, "after")
    expected = list(expected or [])
    for name in expected:
        if b and name not in b:
            errors.append(f"previous snapshot is missing expected CRD {name}")
        if a and name not in a:
            errors.append(f"after snapshot is missing expected CRD {name}")
    missing = sorted(k for k in b if k not in a)
    extra = sorted(k for k in a if k not in b)
    changed = sorted(k for k in b if k in a and crd_entry(b[k])[0] != crd_entry(a[k])[0])
    structural, optional_additions, optional_fields, reasons = [], [], {}, {}
    for name in sorted(k for k in b if k in a and crd_entry(b[k])[1] != crd_entry(a[k])[1]):
        old_spec, new_spec = crd_entry(b[name])[2], crd_entry(a[name])[2]
        if isinstance(old_spec, dict) and isinstance(new_spec, dict):
            added, problem = structure_additions(old_spec, drop_new_rules(old_spec, new_spec))
            if problem is None:
                optional_additions.append(name)
                optional_fields[name] = added
                continue
            reasons[name] = problem
        else:
            reasons[name] = "only structure hashes are recorded and they differ"
        structural.append(name)
    valid = not errors
    compatible = valid and not missing and not structural
    return {"valid": valid, "match": compatible, "compatible": compatible,
            "exact_match": valid and not missing and not extra and not changed,
            "missing": missing, "extra": extra, "changed": changed, "structural_changes": structural,
            "optional_additions": optional_additions, "optional_fields": optional_fields,
            "structural_reasons": reasons,
            "errors": errors, "error": "; ".join(errors),
            "expected_count": len(expected), "before_count": len(b), "after_count": len(a)}


def cmd_crds_snapshot(args):
    try:
        snap = crds_snapshot()
    except Exception as e:
        snap = {"crds": {}, "error": str(e)}
    write_json(args.out, snap)


def cmd_crds_check(args):
    errors = []
    try:
        with open(args.before, encoding="utf-8") as f:
            before = json.load(f)
    except Exception as e:
        before = {"crds": {}, "error": f"cannot read {args.before}: {e}"}
        errors.append(before["error"])
    try:
        with open(args.after, encoding="utf-8") as f:
            after = json.load(f)
    except Exception as e:
        after = {"crds": {}, "error": f"cannot read {args.after}: {e}"}
        errors.append(after["error"])
    expected = []
    if args.expected:
        try:
            expected = [line.strip() for line in open(args.expected, encoding="utf-8") if line.strip()]
        except Exception as e:
            errors.append(f"cannot read expected CRDs {args.expected}: {e}")
    res = crds_check(before, after, expected)
    if errors:
        res["errors"] = errors + [x for x in res.get("errors", []) if x not in errors]
        res["error"] = "; ".join(res["errors"])
        res["valid"] = False
        res["compatible"] = False
        res["match"] = False
    write_json(args.out, res)


# --------------------------------------------------------------------------------------------------------------------
# Restarts matching and collector drain helpers (used by test/restarts.sh and its tests).


SQL_HASH_BLOCK = 4000


def _check_window_times(ws, we):
    if not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]+", ws or ""):
        raise ValueError(f"invalid window start {ws!r}")
    if not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]+", we or ""):
        raise ValueError(f"invalid window end {we!r}")


def _check_pad(pad):
    if isinstance(pad, bool) or not isinstance(pad, int) or pad < 0:
        raise ValueError(f"invalid window pad {pad!r}")
    return pad


def _hash_window_where(ws, we, pad=0):
    """The where clause for our call records: a wider window (pad seconds on both sides) around the host-clock
    window, because record times use the cluster clock; our session hashes are unique per window."""
    _check_window_times(ws, we)
    pad = _check_pad(pad)
    lo = "toDateTime64('" + ws + "', 9, 'UTC')"
    hi = "toDateTime64('" + we + "', 9, 'UTC')"
    if pad:
        lo += f" - INTERVAL {pad} SECOND"
        hi += f" + INTERVAL {pad} SECOND"
    return ("Timestamp >= " + lo + " AND Timestamp <= " + hi + " AND LogAttributes['ambit.kind'] = '' "
            "AND mapContains(LogAttributes, 'ambit.session.client') "
            "AND LogAttributes['ambit.session.client'] != ''")


def _validate_hashes(dispatched):
    hashes = []
    for h in dispatched:
        if not isinstance(h, str) or not re.fullmatch(r"[0-9a-f]{16}", h):
            raise ValueError(f"invalid session hash {h!r}")
        hashes.append(h)
    hashes = sorted(set(hashes))
    if not hashes:
        raise ValueError("no dispatched session hashes to match")
    return hashes


def _blocks(hashes, n=SQL_HASH_BLOCK):
    for i in range(0, len(hashes), n):
        yield hashes[i:i + n]


def restarts_match_sql(dispatched, ws, we, pad=0):
    """ClickHouse multi-query script for a window, sent to clickhouse-client on stdin (no hash ever goes into a
    command argument). The hashes are split into blocks (at most SQL_HASH_BLOCK per statement, so every statement is
    far below Linux's 128 KiB argument limit and ClickHouse's max_query_size) and a final statement counts all
    nonempty-session rows of the window; unrelated_rows = total_nonempty - matched_rows. Rows of any other session
    hash are never counted as our records; per-hash counts give matched rows/distinct, duplicate rows/hashes.
    Each statement prints one TSV row: 'block', matched_rows, matched_distinct, duplicate_rows, duplicate_hashes, 0;
    the last prints 'total', 0, 0, 0, 0, total_nonempty."""
    hashes = _validate_hashes(dispatched)
    where = _hash_window_where(ws, we, pad)
    stmts = []
    for block in _blocks(hashes):
        in_list = ",".join("'" + h + "'" for h in block)
        stmts.append("SELECT 'block', ifNull(sum(c), 0), count(), ifNull(sum(c - 1), 0), countIf(c > 1), 0 FROM ("
                     "SELECT LogAttributes['ambit.session.client'] AS h, count() AS c FROM otel.otel_logs "
                     "WHERE " + where + " AND LogAttributes['ambit.session.client'] IN (" + in_list + ") GROUP BY h)")
    stmts.append("SELECT 'total', 0, 0, 0, 0, count() FROM otel.otel_logs WHERE " + where)
    return ";\n".join(stmts) + "\n"


def parse_match_rows(text):
    """Aggregate the block/total rows of restarts_match_sql; returns the same keys as the old single row plus
    total_nonempty_rows and blocks."""
    matched_rows = matched_distinct = duplicate_rows = duplicate_hashes = 0
    total_nonempty = None
    blocks = 0
    for line in (text or "").splitlines():
        line = line.strip()
        if not line:
            continue
        cols = line.split("\t")
        if len(cols) < 6 or cols[0] not in ("block", "total") or not all(c.strip().isdigit() for c in cols[1:6]):
            raise ValueError(f"unexpected ClickHouse match row: {line!r}")
        vals = [int(c) for c in cols[1:6]]
        if cols[0] == "block":
            blocks += 1
            matched_rows += vals[0]
            matched_distinct += vals[1]
            duplicate_rows += vals[2]
            duplicate_hashes += vals[3]
        else:
            if total_nonempty is not None:
                raise ValueError("more than one total row in the ClickHouse match result")
            total_nonempty = vals[4]
    if total_nonempty is None:
        raise ValueError("the ClickHouse match result has no total row")
    return {"matched_rows": matched_rows, "matched_distinct": matched_distinct,
            "duplicate_rows": duplicate_rows, "duplicate_hashes": duplicate_hashes,
            "unrelated_rows": max(0, total_nonempty - matched_rows),
            "total_nonempty_rows": total_nonempty, "blocks": blocks}


def parse_match_line(text):
    """Parse the match result: the current block/total rows, or an old single row of five numbers."""
    t = (text or "").strip()
    parts = t.split("\t")
    if t and len(parts) == 5 and all(p.strip().isdigit() for p in parts):
        keys = ("matched_rows", "matched_distinct", "duplicate_rows", "duplicate_hashes", "unrelated_rows")
        return {k: int(parts[i]) for i, k in enumerate(keys)}
    return parse_match_rows(t)


def read_dispatched(path):
    """Read the session file of a window (hash, or hash TAB dispatch-time TAB result). Returns the hashes."""
    out = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                out.append(line.split()[0])
    return out


def restarts_matched_sql(dispatched, ws, we, pad=0):
    """ClickHouse multi-query script for the distinct dispatched hashes that have a call record in the window; sent on
    stdin, in blocks so no hash goes into a command argument or exceeds max_query_size. Each block prints
    'block' TAB hash rows; the final statement prints 'done'."""
    hashes = _validate_hashes(dispatched)
    where = _hash_window_where(ws, we, pad)
    stmts = []
    for block in _blocks(hashes):
        in_list = ",".join("'" + h + "'" for h in block)
        stmts.append("SELECT 'block', LogAttributes['ambit.session.client'] AS h FROM otel.otel_logs "
                     "WHERE " + where + " AND LogAttributes['ambit.session.client'] IN (" + in_list + ") "
                     "GROUP BY h")
    stmts.append("SELECT 'done', ''")
    return ";\n".join(stmts) + "\n"


def parse_matched_output(text):
    hashes = set()
    done = False
    for line in (text or "").splitlines():
        line = line.rstrip("\r\n")
        if not line.strip():
            continue
        cols = line.split("\t")
        kind = cols[0].strip()
        if kind == "block":
            if len(cols) < 2 or not re.fullmatch(r"[0-9a-f]{16}", cols[1].strip()):
                raise ValueError(f"unexpected matched hash row {line!r}")
            hashes.add(cols[1].strip())
        elif kind == "done":
            done = True
        else:
            raise ValueError(f"unexpected matched hash row {line!r}")
    if not done:
        raise ValueError("the matched hash result has no done row")
    return sorted(hashes)


def restarts_gaps_sql(ws, we, pad=0):
    """ClickHouse query for the audit-gap records (one per ambit.gap.id) whose time range overlaps the window,
    widened by pad seconds on both sides like the matched-record queries when the host and cluster clocks differ."""
    _check_window_times(ws, we)
    pad = _check_pad(pad)
    lo = "toDateTime64('" + ws + "', 9, 'UTC')"
    hi = "toDateTime64('" + we + "', 9, 'UTC')"
    if pad:
        lo += f" - INTERVAL {pad} SECOND"
        hi += f" + INTERVAL {pad} SECOND"
    return ("SELECT LogAttributes['ambit.gap.id'] AS gap_id, any(LogAttributes['ambit.gap.part']) AS part, "
            "any(LogAttributes['ambit.gap.reason']) AS reason, any(LogAttributes['ambit.gap.from']) AS gap_from, "
            "any(LogAttributes['ambit.gap.to']) AS gap_to, min(Timestamp) AS ts FROM otel.otel_logs "
            "WHERE LogAttributes['ambit.kind'] = 'audit-gap' "
            "AND Timestamp >= " + lo + " "
            "AND parseDateTime64BestEffortOrZero(LogAttributes['ambit.gap.from']) <= " + hi + " "
            "GROUP BY LogAttributes['ambit.gap.id'] ORDER BY ts")


def parse_gaps_output(text):
    out = []
    for line in (text or "").splitlines():
        line = line.strip()
        if not line:
            continue
        cols = line.split("\t")
        if len(cols) < 6:
            raise ValueError(f"unexpected audit-gap row: {line!r}")
        out.append({"id": cols[0], "part": cols[1], "reason": cols[2], "from": cols[3], "to": cols[4],
                    "timestamp": cols[5]})
    return out


CONSOLE_REFUSAL_WHERE = ("LogAttributes['ambit.kind'] = 'refusal' AND LogAttributes['ambit.refusal.area'] = 'console-api' "
                         "AND LogAttributes['ambit.refusal'] = 'not-signed-in' "
                         "AND LogAttributes['ambit.refusal.route'] = 'GET /api/keys' "
                         "AND LogAttributes['ambit.refusal.status'] = '401'")


def restarts_console_sql(ws, we, pad=0):
    """ClickHouse query for the console refusal records our small console load produces (one per answered 401),
    widened by pad seconds on both sides like the other queries when the host and cluster clocks differ."""
    _check_window_times(ws, we)
    pad = _check_pad(pad)
    lo = "toDateTime64('" + ws + "', 9, 'UTC')"
    hi = "toDateTime64('" + we + "', 9, 'UTC')"
    if pad:
        lo += f" - INTERVAL {pad} SECOND"
        hi += f" + INTERVAL {pad} SECOND"
    return ("SELECT count() AS records, sum(toUInt32OrZero(LogAttributes['ambit.refusal.suppressed'])) AS suppressed "
            "FROM otel.otel_logs WHERE " + CONSOLE_REFUSAL_WHERE +
            " AND Timestamp >= " + lo + " AND Timestamp <= " + hi)


def restarts_masking_sql(ws, we, pad=0):
    """ClickHouse query for the guard masking records of the upgrade audit: rows and distinct call IDs for the
    crm_get_rows calls that the guard masked (one masking record per completed MCP call)."""
    where = _hash_window_where(ws, we, pad).split(" AND LogAttributes['ambit.kind'] = ''")[0]
    return ("SELECT count(), uniqExact(LogAttributes['ambit.call_id']) FROM otel.otel_logs WHERE " + where +
            " AND LogAttributes['ambit.kind'] = 'masking' AND LogAttributes['mcp.target'] = 'crm'")


def upgrade_gateway_calls_sql(dispatched, ws, we, pad=0):
    """Multi-query script on stdin: gateway call ID and row count for each dispatched MCP hash in the window."""
    hashes = _validate_hashes(dispatched)
    where = _hash_window_where(ws, we, pad)
    stmts = []
    for block in _blocks(hashes):
        in_list = ",".join("'" + h + "'" for h in block)
        stmts.append("SELECT 'block', LogAttributes['ambit.session.client'] AS h, LogAttributes['ambit.call_id'] AS cid, count() "
                     "FROM otel.otel_logs WHERE " + where + " AND LogAttributes['ambit.session.client'] IN (" + in_list + ") "
                     "GROUP BY h, cid ORDER BY h, cid")
    stmts.append("SELECT 'done', '', '', 0")
    return ";\n".join(stmts) + "\n"


def upgrade_masking_ids_sql(ws, we, pad=0):
    """Query: guard masking record count for each ambit.call_id of crm calls in the window."""
    _check_window_times(ws, we)
    pad = _check_pad(pad)
    lo = "toDateTime64('" + ws + "', 9, 'UTC')"
    hi = "toDateTime64('" + we + "', 9, 'UTC')"
    if pad:
        lo += f" - INTERVAL {pad} SECOND"
        hi += f" + INTERVAL {pad} SECOND"
    return ("SELECT 'row', LogAttributes['ambit.call_id'] AS id, count() FROM otel.otel_logs "
            "WHERE LogAttributes['ambit.kind'] = 'masking' AND LogAttributes['mcp.target'] = 'crm' "
            "AND LogAttributes['ambit.call_id'] != '' AND Timestamp >= " + lo + " AND Timestamp <= " + hi +
            " GROUP BY id ORDER BY id;\nSELECT 'done', '', 0")


def parse_console_output(text):
    line = (text or "").strip().splitlines()
    if not line:
        raise ValueError("empty console record result")
    cols = line[-1].strip().split("\t")
    if len(cols) < 2 or not cols[0].isdigit() or not cols[1].isdigit():
        raise ValueError(f"unexpected console record row: {line[-1]!r}")
    return {"records": int(cols[0]), "suppressed": int(cols[1])}


def collector_drained(metrics_text):
    """Read the internal Prometheus metrics of every collector pod: the clickhouse exporter is drained when the
    retry/sending queue and the in-flight export requests (including retry backoff) are 0 on every pod. Returns a
    dict with available, drained, queue_size and in_flight_requests (the largest of the pods)."""
    queues = []
    inflights = []
    for line in (metrics_text or "").splitlines():
        if not line or line.startswith("#"):
            continue
        if not (line.startswith("otelcol_exporter_queue_size") or line.startswith("otelcol_exporter_in_flight_requests")):
            continue
        if 'exporter="clickhouse"' not in line:
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        try:
            value = float(parts[-1])
        except ValueError:
            continue
        if parts[0].startswith("otelcol_exporter_queue_size"):
            queues.append(value)
        elif parts[0].startswith("otelcol_exporter_in_flight_requests"):
            inflights.append(value)
    available = bool(queues) and bool(inflights)
    drained = available and all(v <= 0 for v in queues) and all(v <= 0 for v in inflights)
    return {"available": available, "drained": drained,
            "queue_size": max(queues) if queues else None,
            "in_flight_requests": max(inflights) if inflights else None}


def cmd_restarts_match_sql(args):
    try:
        print(restarts_match_sql(read_dispatched(args.dispatched), args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_restarts_matched_sql(args):
    try:
        print(restarts_matched_sql(read_dispatched(args.dispatched), args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_restarts_matched_parse(args):
    wid = args.wid.replace("\t", " ").replace("\n", " ")
    try:
        rows = ["%s\tok" % wid]
        for h in parse_matched_output(open(args.file, encoding="utf-8").read()):
            rows.append("%s\thash\t%s" % (wid, h))
        print("\n".join(rows))
    except Exception as e:
        print("%s\terror\t%s" % (wid, str(e).replace("\t", " ").replace("\n", " ")))


def cmd_restarts_gaps_sql(args):
    try:
        print(restarts_gaps_sql(args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_restarts_gaps_parse(args):
    wid = args.wid.replace("\t", " ").replace("\n", " ")
    try:
        gaps = parse_gaps_output(open(args.file, encoding="utf-8").read())
        rows = ["%s\tok" % wid]
        for g in gaps:
            vals = [g["id"], g["part"], g["reason"], g["from"], g["to"], g["timestamp"]]
            vals = [str(v).replace("\t", " ").replace("\n", " ") for v in vals]
            rows.append("%s\tgap\t%s" % (wid, "\t".join(vals)))
        print("\n".join(rows))
    except Exception as e:
        print("%s\terror\t%s" % (wid, str(e).replace("\t", " ").replace("\n", " ")))


def cmd_restarts_masking_sql(args):
    try:
        print(restarts_masking_sql(args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_restarts_console_sql(args):
    try:
        print(restarts_console_sql(args.start, args.end, args.pad_seconds))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_restarts_console_parse(args):
    wid = args.wid.replace("\t", " ").replace("\n", " ")
    try:
        c = parse_console_output(open(args.file, encoding="utf-8").read())
        print("%s\tok\t%d\t%d" % (wid, c["records"], c["suppressed"]))
    except Exception as e:
        print("%s\terror\t%s" % (wid, str(e).replace("\t", " ").replace("\n", " ")))


def cmd_restarts_match_parse(args):
    try:
        print(json.dumps(parse_match_line(open(args.file, encoding="utf-8").read())))
    except Exception as e:
        print(str(e), file=sys.stderr)
        sys.exit(2)


def cmd_collector_drain(args):
    try:
        text = open(args.file, encoding="utf-8", errors="replace").read()
    except OSError:
        text = ""
    print(json.dumps(collector_drained(text)))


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
    pr.add_argument("--gaps", default="", help="TSV of per-window audit-gap query results (wid ok / wid gap ... / wid error ...)")
    pr.add_argument("--matched", default="", help="TSV of per-window matched hash lists (wid ok / wid hash H / wid error ...)")
    pr.add_argument("--console", default="", help="TSV of per-window console refusal record counts (wid ok records suppressed)")
    pr.add_argument("--settle", default="", help="TSV of the seconds each window needed to settle (wid seconds confirmed)")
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

    pmc = sub.add_parser("mcp-check", help="check a JSON or SSE MCP response (result for the request id, no JSON-RPC error, no isError)")
    pmc.add_argument("--file", required=True)
    pmc.add_argument("--id", type=int, default=3, help="JSON-RPC request id of the tools/call response (default 3)")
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
    pck.add_argument("--expected", default="", help="file with CRD names that both snapshots must contain")
    pck.add_argument("--out", required=True)
    pck.set_defaults(func=cmd_crds_check)

    prm = sub.add_parser("restarts-match-sql", help="print the ClickHouse join query for the dispatched session hashes")
    prm.add_argument("--dispatched", required=True)
    prm.add_argument("--start", required=True)
    prm.add_argument("--end", required=True)
    prm.add_argument("--pad-seconds", type=int, default=0, help="widen the time window by this many seconds on both sides")
    prm.set_defaults(func=cmd_restarts_match_sql)

    prp = sub.add_parser("restarts-match-parse", help="parse the ClickHouse match result row")
    prp.add_argument("--file", required=True)
    prp.set_defaults(func=cmd_restarts_match_parse)

    pmm = sub.add_parser("restarts-matched-sql", help="print the ClickHouse query for distinct matched hashes of the dispatched set")
    pmm.add_argument("--dispatched", required=True)
    pmm.add_argument("--start", required=True)
    pmm.add_argument("--end", required=True)
    pmm.add_argument("--pad-seconds", type=int, default=0, help="widen the time window by this many seconds on both sides")
    pmm.set_defaults(func=cmd_restarts_matched_sql)

    pmp = sub.add_parser("restarts-matched-parse", help="parse the matched hash lines into wid ok / wid hash rows")
    pmp.add_argument("--wid", required=True)
    pmp.add_argument("--file", required=True)
    pmp.set_defaults(func=cmd_restarts_matched_parse)

    pgs = sub.add_parser("restarts-gaps-sql", help="print the ClickHouse query for audit-gap records overlapping a window")
    pgs.add_argument("--start", required=True)
    pgs.add_argument("--end", required=True)
    pgs.add_argument("--pad-seconds", type=int, default=0)
    pgs.set_defaults(func=cmd_restarts_gaps_sql)

    pgp = sub.add_parser("restarts-gaps-parse", help="parse audit-gap rows into wid ok / wid gap rows")
    pgp.add_argument("--wid", required=True)
    pgp.add_argument("--file", required=True)
    pgp.set_defaults(func=cmd_restarts_gaps_parse)

    pcs = sub.add_parser("restarts-console-sql", help="print the ClickHouse query for console refusal records of the console load")
    pcs.add_argument("--start", required=True)
    pcs.add_argument("--end", required=True)
    pcs.add_argument("--pad-seconds", type=int, default=0)
    pcs.set_defaults(func=cmd_restarts_console_sql)

    pms = sub.add_parser("restarts-masking-sql", help="print the ClickHouse query for guard masking records of the upgrade audit")
    pms.add_argument("--start", required=True)
    pms.add_argument("--end", required=True)
    pms.add_argument("--pad-seconds", type=int, default=0)
    pms.set_defaults(func=cmd_restarts_masking_sql)

    pcp = sub.add_parser("restarts-console-parse", help="parse the console refusal count row into wid ok records suppressed")
    pcp.add_argument("--wid", required=True)
    pcp.add_argument("--file", required=True)
    pcp.set_defaults(func=cmd_restarts_console_parse)

    pcd = sub.add_parser("collector-drain", help="read collector exporter queue and in-flight metrics")
    pcd.add_argument("--file", required=True)
    pcd.set_defaults(func=cmd_collector_drain)

    pgc = sub.add_parser("upgrade-gateway-calls-sql", help="print the ClickHouse script for gateway call IDs of MCP hashes")
    pgc.add_argument("--dispatched", required=True)
    pgc.add_argument("--start", required=True)
    pgc.add_argument("--end", required=True)
    pgc.add_argument("--pad-seconds", type=int, default=0)
    pgc.set_defaults(func=cmd_upgrade_gateway_calls_sql)
    pmi = sub.add_parser("upgrade-masking-ids-sql", help="print the ClickHouse query for guard masking counts per call ID")
    pmi.add_argument("--start", required=True)
    pmi.add_argument("--end", required=True)
    pmi.add_argument("--pad-seconds", type=int, default=0)
    pmi.set_defaults(func=cmd_upgrade_masking_ids_sql)
    pct = sub.add_parser("upgrade-console-times-sql", help="print the ClickHouse query for console refusal record times")
    pct.add_argument("--start", required=True)
    pct.add_argument("--end", required=True)
    pct.add_argument("--pad-seconds", type=int, default=0)
    pct.set_defaults(func=cmd_upgrade_console_times_sql)

    put = sub.add_parser("upgrade-templates", help="part, workload and pod template hash of the workloads on stdin")
    put.add_argument("--out", required=True)
    put.set_defaults(func=cmd_upgrade_templates)

    pua = sub.add_parser("upgrade-audit", help="build upgrade_audit for rollback.json from the load and ClickHouse results")
    pua.add_argument("--stats", default="", help="TSV rows: path and load stats JSON file")
    pua.add_argument("--sessions", default="")
    pua.add_argument("--path-sessions", default="")
    pua.add_argument("--parts-before", default="")
    pua.add_argument("--parts-after", default="")
    pua.add_argument("--templates-before", default="")
    pua.add_argument("--templates-after", default="")
    pua.add_argument("--part-samples", default="")
    pua.add_argument("--mcp-sessions", default="")
    pua.add_argument("--gateway-calls", default="")
    pua.add_argument("--masking-ids", default="")
    pua.add_argument("--counts", default="")
    pua.add_argument("--matched", default="")
    pua.add_argument("--gaps", default="")
    pua.add_argument("--masking", default="")
    pua.add_argument("--console-actions", default="")
    pua.add_argument("--console-records", default="")
    pua.add_argument("--clock")
    pua.add_argument("--allow-duplicates", default="1")
    pua.add_argument("--previous-version", default="")
    pua.add_argument("--candidate-version", default="")
    pua.add_argument("--started", default="")
    pua.add_argument("--ended", default="")
    pua.add_argument("--upgrade-started", default="")
    pua.add_argument("--upgrade-ready", default="")
    pua.add_argument("--not-measured", default=None, help="write measured=false with this reason instead")
    pua.add_argument("--claim-failed", default="", help="compute the numbers, then mark the claim not measured for this reason")
    pua.add_argument("--out", required=True)
    pua.set_defaults(func=cmd_upgrade_audit)

    args = ap.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
