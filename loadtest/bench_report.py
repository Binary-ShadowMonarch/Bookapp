#!/usr/bin/env python3
"""Render a Bookapp benchmark run summary from k6 summary-export JSON files.

Called by loadtest/run-bench.sh. Standard library only.
"""

import argparse
import json
import os
import re
import subprocess


UNITS_TO_MIB = {
    "b": 1.0 / (1024 * 1024),
    "kb": 1000.0 / (1024 * 1024),
    "kib": 1.0 / 1024,
    "mb": 1000.0 * 1000.0 / (1024 * 1024),
    "mib": 1.0,
    "gb": 1000.0 * 1000.0 * 1000.0 / (1024 * 1024),
    "gib": 1024.0,
    "tb": 1000.0**4 / (1024 * 1024),
    "tib": 1024.0 * 1024.0,
}


def metric_values(metrics, name):
    metric = metrics.get(name)
    if not isinstance(metric, dict):
        return {}
    # k6 v1.x exports flat values; some older releases nest them under "values".
    if isinstance(metric.get("values"), dict):
        merged = dict(metric)
        merged.update(metric["values"])
        return merged
    return metric


def as_float(value):
    if value is None:
        return None
    try:
        return float(value)
    except (TypeError, ValueError):
        return None


def parse_k6_summary(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    metrics = data.get("metrics", {})

    reqs = metric_values(metrics, "http_reqs")
    count = as_float(reqs.get("count"))
    rps = as_float(reqs.get("rate"))

    failed = metric_values(metrics, "http_req_failed")
    error_rate = as_float(failed.get("rate"))
    if error_rate is None:
        error_rate = as_float(failed.get("value"))

    duration = metric_values(metrics, "http_req_duration")
    p50 = as_float(duration.get("p(50)"))
    if p50 is None:
        p50 = as_float(duration.get("med"))
    p95 = as_float(duration.get("p(95)"))
    p99 = as_float(duration.get("p(99)"))

    return {
        "requests": count,
        "rps": rps,
        "error_rate": error_rate,
        "p50_ms": p50,
        "p95_ms": p95,
        "p99_ms": p99,
    }


def parse_mem_mib(text):
    match = re.match(r"\s*([0-9.]+)\s*([A-Za-z]+)", text)
    if not match:
        return None
    value = float(match.group(1))
    unit = match.group(2).lower()
    factor = UNITS_TO_MIB.get(unit)
    if factor is None:
        return None
    return value * factor


def parse_peak_stats(path):
    """Return peak aggregate CPU % and memory MiB across docker stats samples."""
    if not os.path.exists(path):
        return {"peak_cpu_pct": None, "peak_mem_mib": None}

    samples = []
    current = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            if line == "--":
                if current:
                    samples.append(current)
                    current = []
                continue
            parts = line.split("|")
            if len(parts) != 3:
                continue
            name, cpu_text, mem_text = parts
            cpu = as_float(cpu_text.strip().rstrip("%"))
            mem_usage = mem_text.split("/", 1)[0].strip()
            mem = parse_mem_mib(mem_usage)
            current.append((name, cpu, mem))
    if current:
        samples.append(current)

    peak_cpu = None
    peak_mem = None
    for sample in samples:
        cpu_values = [c for _, c, _ in sample if c is not None]
        mem_values = [m for _, _, m in sample if m is not None]
        if cpu_values:
            total_cpu = sum(cpu_values)
            peak_cpu = total_cpu if peak_cpu is None else max(peak_cpu, total_cpu)
        if mem_values:
            total_mem = sum(mem_values)
            peak_mem = total_mem if peak_mem is None else max(peak_mem, total_mem)

    return {"peak_cpu_pct": peak_cpu, "peak_mem_mib": peak_mem}


def fmt(value, digits=2, suffix=""):
    if value is None:
        return "n/a"
    return f"{value:.{digits}f}{suffix}"


def run_command(args):
    try:
        result = subprocess.run(
            args,
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        output = (result.stdout or "") + (result.stderr or "")
        return output.strip() or "(no output)"
    except Exception as exc:  # noqa: BLE001
        return f"unavailable: {exc}"


def render(args):
    rows = []
    with open(args.runs_tsv, encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if not line:
                continue
            fields = line.split("\t")
            if len(fields) != 7:
                raise SystemExit(f"invalid runs.tsv row: {line!r}")
            scenario, run_no, summary_path, stats_path, tx_before, tx_after, k6_status = fields
            summary = parse_k6_summary(summary_path)
            peaks = parse_peak_stats(stats_path)
            count = summary["requests"]
            tx_per_req = None
            try:
                delta = float(tx_after) - float(tx_before)
                if count:
                    tx_per_req = delta / count
            except (TypeError, ValueError):
                tx_per_req = None
            rows.append(
                {
                    "scenario": scenario,
                    "run": int(run_no),
                    "summary_path": summary_path,
                    "k6_status": int(k6_status),
                    **summary,
                    **peaks,
                    "tx_per_req": tx_per_req,
                }
            )

    scenarios = []
    for row in rows:
        if row["scenario"] not in scenarios:
            scenarios.append(row["scenario"])

    lines = []
    lines.append(f"# Bookapp load test: {args.label}")
    lines.append("")
    lines.append(f"- **Date (UTC):** {args.date}")
    lines.append(f"- **Label:** `{args.label}`")
    lines.append(f"- **Git ref:** `{args.ref}` (`{args.sha}`)")
    lines.append(f"- **Commit:** {args.subject}")
    if args.harness_patch:
        patch_sha, _, patch_subject = args.harness_patch.partition(" ")
        lines.append(
            f"- **Harness patch:** `{patch_sha[:8]}` {patch_subject} — "
            "applied on top because this ref predates it; without it every "
            "`/api/protected/*` request returns 404."
        )
    lines.append(f"- **k6:** `{args.k6_version}`")
    lines.append(f"- **Seed:** {args.num_books} books x {args.book_size_mb} MB, user `{args.email}` via `loadtest/seed.sh`")
    lines.append(f"- **Target:** backend directly at `{args.base}` (worktree's own compose stack, isolated project, no nginx rate limits)")
    lines.append(f"- **Command:** `loadtest/run-bench.sh {args.label} {args.ref}`")
    lines.append("")
    lines.append("## Environment")
    lines.append("")
    lines.append("```text")
    lines.append(f"$ uname -a\n{run_command(['uname', '-a'])}")
    lines.append("")
    lines.append(f"$ free -h\n{run_command(['free', '-h'])}")
    lines.append("")
    lines.append(f"$ docker version --format '{{{{.Client.Version}}}}'\n{run_command(['docker', 'version', '--format', '{{.Client.Version}}'])}")
    lines.append("```")
    lines.append("")
    lines.append("### lscpu")
    lines.append("")
    lines.append("```text")
    lines.append(run_command(["lscpu"]))
    lines.append("```")
    lines.append("")
    lines.append("## Results")
    lines.append("")
    lines.append("Each script ran three times; the median-RPS run is the one reported as the result.")
    lines.append("Peaks are from `docker stats --no-stream` sampled during each run (sum over the stack's containers).")
    lines.append("DB transactions per request = `xact_commit` delta / k6 request count.")
    lines.append("")

    for scenario in scenarios:
        scenario_rows = [r for r in rows if r["scenario"] == scenario]
        ordered = sorted(scenario_rows, key=lambda r: (r["rps"] is None, r["rps"] or 0.0))
        median = ordered[len(ordered) // 2] if ordered else None
        lines.append(f"### {scenario}.js")
        lines.append("")
        lines.append("| Run | RPS | p50 (ms) | p95 (ms) | p99 (ms) | Error rate | Peak CPU % | Peak mem (MiB) | DB tx/req | k6 exit |")
        lines.append("|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
        for row in scenario_rows:
            is_median = median is not None and row["run"] == median["run"]
            run_label = f"**{row['run']}**" if is_median else str(row["run"])
            rps = f"**{row['rps']:.2f}**" if is_median and row["rps"] is not None else fmt(row["rps"])
            p95 = f"**{row['p95_ms']:.2f}**" if is_median and row["p95_ms"] is not None else fmt(row["p95_ms"])
            lines.append(
                "| "
                + " | ".join(
                    [
                        run_label,
                        rps,
                        fmt(row["p50_ms"]),
                        p95,
                        fmt(row["p99_ms"]),
                        fmt(
                            None if row["error_rate"] is None else row["error_rate"] * 100,
                            3,
                            "%",
                        ),
                        fmt(row["peak_cpu_pct"], 1),
                        fmt(row["peak_mem_mib"], 1),
                        fmt(row["tx_per_req"], 3),
                        str(row["k6_status"]),
                    ]
                )
                + " |"
            )
        lines.append("")
        if median is not None:
            lines.append(
                f"Median-RPS run: **Run {median['run']}** — {fmt(median['rps'])} req/s, "
                f"p50 {fmt(median['p50_ms'])} ms, p95 {fmt(median['p95_ms'])} ms, "
                f"p99 {fmt(median['p99_ms'])} ms, "
                f"errors {fmt(None if median['error_rate'] is None else median['error_rate'] * 100, 3, '%')}, "
                f"{fmt(median['tx_per_req'], 3)} DB tx/request."
            )
            lines.append("")
        lines.append("Raw k6 summary JSON:")
        lines.append("")
        for row in scenario_rows:
            lines.append(f"- `{os.path.basename(row['summary_path'])}`")
        lines.append("")

    lines.append("## Notes")
    lines.append("")
    lines.append("- Login throughput is bcrypt-bound by design (cost 12 on all three runs); the protected endpoints are the optimisation story.")
    lines.append("- These are local load-test numbers, not production traffic.")
    lines.append("")

    os.makedirs(os.path.dirname(args.out_md), exist_ok=True)
    with open(args.out_md, "w", encoding="utf-8") as f:
        f.write("\n".join(lines))
    print(f"wrote {args.out_md}")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--label", required=True)
    parser.add_argument("--ref", required=True)
    parser.add_argument("--sha", required=True)
    parser.add_argument("--subject", required=True)
    parser.add_argument("--harness-patch", default="")
    parser.add_argument("--date", required=True)
    parser.add_argument("--runs-tsv", required=True)
    parser.add_argument("--out-md", required=True)
    parser.add_argument("--k6-version", required=True)
    parser.add_argument("--base", required=True)
    parser.add_argument("--num-books", required=True)
    parser.add_argument("--book-size-mb", required=True)
    parser.add_argument("--email", required=True)
    args = parser.parse_args()
    render(args)


if __name__ == "__main__":
    main()
