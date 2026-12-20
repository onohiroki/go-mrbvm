#!/usr/bin/env python3
"""Run the macro-languages benchmark suite across the five supported targets.

Targets:
  - CPython
  - CRuby
  - mruby 4.1.1
  - go-mrbc + go-mrbvm (gomruby)
  - py2mrb + go-mrbvm (py2mrb compile, gomruby run)

The runner first verifies that every target prints the exact same stdout,
then reports median and minimum wall-clock times per workload.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass


ROOT = Path(__file__).resolve().parent.parent
WORKLOAD_ROOT = ROOT / "workloads"


@dataclass
class ToolPaths:
    python: str
    ruby: str
    mruby: str
    mrbc: str
    gomrbc: str
    gomruby: str
    py2mrb: str
    py2mrb_runtime: str | None


@dataclass
class Result:
    mode: str
    workload: str
    target: str
    median_ms: float
    min_ms: float
    prepared_ms: float | None = None


def default_path(candidates: list[Path], name: str, env: str) -> str:
    value = os.environ.get(env)
    if value:
        return value
    for candidate in candidates:
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    return shutil.which(name) or name


def default_py2mrb_runtime(py2mrb: str) -> str | None:
    value = os.environ.get("PY2MRB_RUNTIME")
    if value:
        return value
    binary = Path(py2mrb)
    if binary.is_absolute() or "/" in py2mrb:
        resolved = Path(py2mrb).resolve()
        candidates = [
            resolved.parent / "runtime" / "pylib" / "pylib.mrb",
            resolved.parent.parent / "runtime" / "pylib" / "pylib.mrb",
        ]
        for candidate in candidates:
            if candidate.is_file():
                return str(candidate)
    for parent in ROOT.parents:
        candidate = parent / "py2mrb" / "runtime" / "pylib" / "pylib.mrb"
        if candidate.is_file():
            return str(candidate)
    return None


def resolve_tools(args: argparse.Namespace) -> ToolPaths:
    repo_root = ROOT.parent.parent  # .../go-mrbvm
    mruby_bin = repo_root / "mruby" / "build" / "host" / "bin"
    python = args.python or sys.executable
    ruby = args.ruby or default_path([], "ruby", "RUBY")
    mruby = args.mruby or default_path([mruby_bin / "mruby"], "mruby", "MRUBY")
    mrbc = args.mrbc or default_path(
        [Path(mruby).resolve().parent / "mrbc", mruby_bin / "mrbc"], "mrbc", "MRBC"
    )
    gomrbc = args.gomrbc or default_path([], "gomrbc", "GOMRBC")
    gomruby = args.gomruby or default_path([], "gomruby", "GOMRUBY")
    py2mrb = args.py2mrb or default_path([], "py2mrb", "PY2MRB")
    runtime = args.py2mrb_runtime or default_py2mrb_runtime(py2mrb)
    return ToolPaths(python, ruby, mruby, mrbc, gomrbc, gomruby, py2mrb, runtime)


def detect_ruby_version(ruby: str, cwd: str) -> str | None:
    """Find the active CRuby version so rbenv shims work from any directory."""
    if os.environ.get("RBENV_VERSION"):
        return os.environ["RBENV_VERSION"]
    try:
        proc = subprocess.run(
            [ruby, "-e", "print RUBY_VERSION"],
            cwd=cwd,
            capture_output=True,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    version = proc.stdout.strip()
    return version if proc.returncode == 0 and version else None


def child_env(ruby_version: str | None) -> dict[str, str]:
    env = os.environ.copy()
    if ruby_version:
        env.setdefault("RBENV_VERSION", ruby_version)
    return env


def resolve_ruby_executable(ruby: str, ruby_version: str | None, cwd: str) -> str:
    """Use RbConfig.ruby to bypass rbenv shim startup overhead."""
    env = child_env(ruby_version)
    try:
        proc = subprocess.run(
            [ruby, "-e", "print RbConfig.ruby"],
            cwd=cwd,
            env=env,
            capture_output=True,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.SubprocessError):
        return ruby
    resolved = proc.stdout.strip()
    if proc.returncode == 0 and resolved and Path(resolved).is_file():
        return resolved
    return ruby


def run_steps(
    steps: list[list[str]],
    cwd: str,
    env: dict[str, str],
    timeout: float,
) -> str:
    stdout = ""
    for index, command in enumerate(steps):
        proc = subprocess.run(
            command,
            cwd=cwd,
            env=env,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if proc.returncode != 0:
            raise RuntimeError(
                f"command failed ({proc.returncode}): {' '.join(command)}\n"
                f"stdout: {proc.stdout}\nstderr: {proc.stderr}"
            )
        if index == len(steps) - 1:
            stdout = proc.stdout
    return stdout


def discover_workloads(filter_value: str | None) -> list[str]:
    names = sorted(
        path.name
        for path in WORKLOAD_ROOT.iterdir()
        if path.is_dir()
        and (path / "main.py").is_file()
        and (path / "main.rb").is_file()
    )
    if filter_value:
        wanted = [name.strip() for name in filter_value.split(",") if name.strip()]
        missing = [name for name in wanted if name not in names]
        if missing:
            raise SystemExit(f"unknown workload(s): {', '.join(missing)}")
        names = wanted
    if not names:
        raise SystemExit(f"no workloads found under {WORKLOAD_ROOT}")
    return names


def py2mrb_command(tools: ToolPaths, py: Path, out: Path) -> list[str]:
    command = [tools.py2mrb, "-o", str(out)]
    if tools.py2mrb_runtime:
        command.extend(["-runtime", tools.py2mrb_runtime])
    command.append(str(py))
    return command


def source_targets(
    tools: ToolPaths, workload: str, work: Path
) -> list[tuple[str, list[list[str]]]]:
    directory = WORKLOAD_ROOT / workload
    py = directory / "main.py"
    rb = directory / "main.rb"
    return [
        ("CPython", [[tools.python, "-I", str(py)]]),
        ("CRuby", [[tools.ruby, "--disable-gems", str(rb)]]),
        ("mruby", [[tools.mruby, str(rb)]]),
        ("go-mrbc+go-mrbvm", [[tools.gomruby, str(rb)]]),
        (
            "py2mrb+go-mrbvm",
            [
                py2mrb_command(tools, py, work / (workload + "-source.mrb")),
                [tools.gomruby, str(work / (workload + "-source.mrb"))],
            ],
        ),
    ]


def prepare_bytecode(
    tools: ToolPaths, workload: str, work: Path
) -> list[tuple[str, float, list[list[str]]]]:
    directory = WORKLOAD_ROOT / workload
    py = directory / "main.py"
    rb = directory / "main.rb"
    specs = [
        (
            "mruby",
            [tools.mrbc, "-o", str(work / (workload + "-mruby.mrb")), str(rb)],
            [tools.mruby, str(work / (workload + "-mruby.mrb"))],
        ),
        (
            "go-mrbc+go-mrbvm",
            [tools.gomrbc, "-o", str(work / (workload + "-gomrbc.mrb")), str(rb)],
            [tools.gomruby, str(work / (workload + "-gomrbc.mrb"))],
        ),
        (
            "py2mrb+go-mrbvm",
            py2mrb_command(tools, py, work / (workload + "-py2mrb.mrb")),
            [tools.gomruby, str(work / (workload + "-py2mrb.mrb"))],
        ),
    ]
    prepared = []
    for name, compile_cmd, run_cmd in specs:
        start = time.perf_counter()
        run_steps([compile_cmd], str(work), os.environ.copy(), 120)
        elapsed = (time.perf_counter() - start) * 1000.0
        prepared.append((name, elapsed, [run_cmd]))
    return prepared


def cross_targets(
    tools: ToolPaths, workload: str, work: Path
) -> list[tuple[str, float, list[list[str]]]]:
    """Compile once per compiler and run each bytecode on both VMs."""
    directory = WORKLOAD_ROOT / workload
    py = directory / "main.py"
    rb = directory / "main.rb"
    compilers = [
        (
            "go-mrbc",
            [
                tools.gomrbc,
                "-o",
                str(work / (workload + "-cross-go.mrb")),
                str(rb),
            ],
            work / (workload + "-cross-go.mrb"),
        ),
        (
            "mrbc",
            [
                tools.mrbc,
                "-o",
                str(work / (workload + "-cross-ref.mrb")),
                str(rb),
            ],
            work / (workload + "-cross-ref.mrb"),
        ),
        (
            "py2mrb",
            py2mrb_command(tools, py, work / (workload + "-cross-py.mrb")),
            work / (workload + "-cross-py.mrb"),
        ),
    ]
    prepared = []
    for label, compile_cmd, path in compilers:
        start = time.perf_counter()
        run_steps([compile_cmd], str(work), os.environ.copy(), 120)
        elapsed = (time.perf_counter() - start) * 1000.0
        prepared.append((f"mruby ({label})", elapsed, [[tools.mruby, str(path)]]))
        prepared.append((f"go-mrbvm ({label})", elapsed, [[tools.gomruby, str(path)]]))
    return prepared


def measure(
    steps: list[list[str]],
    work: str,
    env: dict[str, str],
    expected: str,
    runs: int,
    warmup: int,
    timeout: float,
) -> tuple[float, float]:
    for _ in range(warmup):
        stdout = run_steps(steps, work, env, timeout)
        if stdout != expected:
            raise RuntimeError(
                f"warmup output mismatch:\n  got:  {stdout!r}\n  want: {expected!r}"
            )
    times: list[float] = []
    for _ in range(runs):
        start = time.perf_counter()
        stdout = run_steps(steps, work, env, timeout)
        elapsed = (time.perf_counter() - start) * 1000.0
        if stdout != expected:
            raise RuntimeError(
                f"output mismatch:\n  got:  {stdout!r}\n  want: {expected!r}"
            )
        times.append(elapsed)
    return statistics.median(times), min(times)


def print_table(results: list[Result], mode: str) -> None:
    ratio_label = "vs mruby" if mode == "cross" else "vs CPython"
    print(
        f"{'workload':<16} {'target':<20} {'median ms':>10} {'min ms':>10}  {ratio_label:>10}"
    )
    print("-" * 74)
    for result in results:
        base = None
        if mode == "cross":
            suffix = result.target.split(" ", 1)[1] if " " in result.target else ""
            wanted = "mruby " + suffix
            base = next(
                (
                    item.median_ms
                    for item in results
                    if item.workload == result.workload and item.target == wanted
                ),
                None,
            )
        else:
            base = next(
                (
                    item.median_ms
                    for item in results
                    if item.workload == result.workload and item.target == "CPython"
                ),
                None,
            )
        ratio = f"{result.median_ms / base:.2f}x" if base else "-"
        print(
            f"{result.workload:<16} {result.target:<20} "
            f"{result.median_ms:>10.1f} {result.min_ms:>10.1f}  {ratio:>10}"
        )


def print_versions(tools: ToolPaths, cwd: str, env: dict[str, str]) -> None:
    commands = [
        ("python", [tools.python, "--version"]),
        ("ruby", [tools.ruby, "--version"]),
        ("mruby", [tools.mruby, "-v"]),
        ("mrbc", [tools.mrbc, "--version"]),
        ("gomrbc", [tools.gomrbc, "--version"]),
        ("gomruby", [tools.gomruby, "-v"]),
        ("py2mrb", [tools.py2mrb, "-v"]),
    ]
    for label, command in commands:
        try:
            proc = subprocess.run(
                command, cwd=cwd, env=env, capture_output=True, text=True, timeout=15
            )
            line = (proc.stdout + proc.stderr).strip().splitlines()
            print(f"{label:<8}: {line[0] if line else '(no version output)'}")
        except (OSError, subprocess.SubprocessError) as error:
            print(f"{label:<8}: unavailable ({error})")


def main() -> int:
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument(
        "--mode", choices=["source", "bytecode", "cross", "all"], default="source"
    )
    parser.add_argument("--runs", type=int, default=5)
    parser.add_argument("--warmup", type=int, default=1)
    parser.add_argument("--timeout", type=float, default=120.0)
    parser.add_argument(
        "--workloads", help="comma-separated workload names (default: all)"
    )
    parser.add_argument("--json", type=Path, help="write results as JSON to this path")
    parser.add_argument(
        "--python", help="CPython executable (default: current interpreter)"
    )
    parser.add_argument("--ruby", help="CRuby executable")
    parser.add_argument("--mruby", help="mruby executable")
    parser.add_argument("--mrbc", help="reference mrbc executable")
    parser.add_argument("--gomrbc", help="go-mrbc executable")
    parser.add_argument("--gomruby", help="go-mrbvm gomruby executable")
    parser.add_argument("--py2mrb", help="py2mrb executable")
    parser.add_argument("--py2mrb-runtime", help="compiled py2mrb runtime (pylib.mrb)")
    args = parser.parse_args()
    if args.runs < 1 or args.warmup < 0:
        parser.error("--runs must be >= 1 and --warmup >= 0")

    tools = resolve_tools(args)
    workloads = discover_workloads(args.workloads)
    modes = ["source", "bytecode", "cross"] if args.mode == "all" else [args.mode]

    results: list[Result] = []

    with tempfile.TemporaryDirectory(prefix="macro-bench-") as tmp:
        work = Path(tmp)
        ruby_version = detect_ruby_version(tools.ruby, str(work))
        tools.ruby = resolve_ruby_executable(tools.ruby, ruby_version, str(work))
        env = child_env(ruby_version)
        print("=== versions ===")
        print_versions(tools, str(work), env)
        for mode in modes:
            print(f"\n=== {mode} ===")
            mode_results: list[Result] = []
            for workload in workloads:
                py = WORKLOAD_ROOT / workload / "main.py"
                expected = run_steps(
                    [[tools.python, "-I", str(py)]], str(work), env, args.timeout
                )
                if mode == "source":
                    targets = [
                        (name, None, steps)
                        for name, steps in source_targets(tools, workload, work)
                    ]
                elif mode == "bytecode":
                    targets = prepare_bytecode(tools, workload, work)
                    for name, prepared_ms, _ in targets:
                        print(f"prepare {workload}/{name}: {prepared_ms:.1f} ms")
                else:
                    targets = cross_targets(tools, workload, work)
                    seen = set()
                    for name, prepared_ms, _ in targets:
                        key = name.split(" ", 1)[1]
                        if key in seen:
                            continue
                        seen.add(key)
                        print(f"prepare {workload}/{key}: {prepared_ms:.1f} ms")
                for target, prepared_ms, steps in targets:
                    try:
                        median_ms, min_ms = measure(
                            steps,
                            str(work),
                            env,
                            expected,
                            args.runs,
                            args.warmup,
                            args.timeout,
                        )
                    except Exception as error:
                        print(f"FAIL {workload}/{target}: {error}", file=sys.stderr)
                        return 1
                    mode_results.append(
                        Result(mode, workload, target, median_ms, min_ms, prepared_ms)
                    )
            print_table(mode_results, mode)
            results.extend(mode_results)

    if args.json:
        args.json.write_text(
            json.dumps(
                [
                    {
                        "mode": item.mode,
                        "workload": item.workload,
                        "target": item.target,
                        "median_ms": item.median_ms,
                        "min_ms": item.min_ms,
                        "prepared_ms": item.prepared_ms,
                    }
                    for item in results
                ],
                indent=2,
            )
            + "\n"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
