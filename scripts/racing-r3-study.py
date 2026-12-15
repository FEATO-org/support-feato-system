#!/usr/bin/env python3
"""SFS #76 (R3): #159 の上で独立検証し、再生可能な結果をローカルに保存する。"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import random
import statistics
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
STAGES = {
    "screen": (range(25001, 25005), 52, "R3-A,R3-B,R3-C,R3-D,R3-E,R3-F,R3-G,R3-H,R3-I,R3-J"),
    "development": (range(25001, 25016), 520, "R3-A,R3-C,R3-G,R3-H,R3-I,R3-J"),
    "independent": (range(76021, 76029), 520, "R3-A,R3-H,R3-J"),
}


def execute(command):
    subprocess.run(command, cwd=ROOT, env=dict(os.environ, GOMAXPROCS="1"), check=True)


def run(stage, folder, cache, jobs):
    folder.mkdir(parents=True, exist_ok=False)
    binary = folder / "r3.test"
    execute(["go", "test", "-mod=readonly", "-c", "-o", binary, "./domain/racing"])
    seeds, weeks, profiles = STAGES[stage]

    def one(seed):
        cmd = [binary, "-test.run", "^TestR3Study$", "-r3-dir", folder,
               "-r3-seed", str(seed), "-r3-weeks", str(weeks),
               "-r3-profiles", profiles]
        if cache:
            cmd += ["-r3-schedule", cache / f"R00-{seed}.jsonl.gz"]
        execute(cmd)

    with ThreadPoolExecutor(max_workers=jobs) as pool:
        list(pool.map(one, seeds))
    summary(stage, folder)
    verify(folder)


def verify(folder):
    # 公開投影は一時領域に限定する。保存済み入力・結果は上書きしない。
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        public = Path(tmp) / "public.json"
        execute(["go", "test", "-mod=readonly", "-count=1", "-v", "./domain/racing",
                 "-run", "^TestR3SavedReplay$", "-args", "-r3-replay", folder,
                 "-r3-projection", public])
        execute(["go", "test", "-mod=readonly", "-count=1", "-v", "./interfaces",
                 "-run", "^TestR3NarrationReplay$", "-args", "-r3-public", public])


def totals(rows):
    return {k: (max if k.startswith("Max") else sum)(row.get(k, 0) for row in rows)
            for k in sorted(set().union(*[row.keys() for row in rows]))}


def combined(rows):
    keys = ["Races", "WinnerChanged", "OrderChanged", "Top3", "DivisionOne", "ChallengeStarts",
            "ChallengeWins", "FirstMargin", "AdjacentMargin", "Gaps", "Large"]
    out = {k: sum(r[k] for r in rows) for k in keys}
    for k in ["FavoriteDays", "FavoriteWeeks"]:
        out[k] = [sum(ns) for ns in zip(*(r[k] for r in rows), strict=True)]
    groups = sorted(set().union(*[r["By"].keys() for r in rows]))
    out["By"] = {k: totals([r["By"].get(k, {}) for r in rows]) for k in groups}
    out["FavoriteStreaks"] = [r["FavoriteRun"] for r in rows]
    out["HorseStreaks"] = [r["LongestHorseRun"] for r in rows]
    out["LargestSharePct"] = [100 * max(r["HorseWins"].values()) / r["Races"] for r in rows]
    out["TopThreeSharePct"] = [100 * sum(sorted(r["HorseWins"].values())[-3:]) / r["Races"]
                               for r in rows]
    return out


def comparison(rows, base, draws):
    def metric(parts):
        def rate(inds):
            return sum(parts[i][0] for i in inds) / sum(parts[i][1] for i in inds)
        return rate

    def describe(stat, scale=100):
        num, ref = [[stat(r) for r in sample] for sample in [rows, base]]
        observed = [scale * n/d for n, d in num]
        rate, control = metric(num), metric(ref)
        overall = range(len(rows))
        values = [scale * rate(ids) for ids in draws]
        changes = [v - scale * control(ids) for v, ids in zip(values, draws, strict=True)]

        def bounds(vals):
            ordered = sorted(vals)
            return [ordered[int(q*(len(vals)-1))] for q in [.025, .975]]

        return dict(value=scale * rate(overall), delta=scale * (rate(overall)-control(overall)),
                    ci=bounds(values), delta_ci=bounds(changes),
                    masters=observed, median=statistics.median(observed))

    def by(key, field="Wins"):
        return describe(lambda r: (r["By"][key][field], r["By"][key]["Starts"]))

    return {
        "Favorite": by("pop/1"),
        "Top3": describe(lambda r: (r["Top3"], r["Races"])),
        "ChallengePerYear": describe(lambda r: (r["ChallengeWins"], r["Races"] / (52*14)), 1),
        "Large": describe(lambda r: (r["Large"], r["Gaps"])),
        **{f"style/{i}": by(f"style/{i}") for i in range(4)},
        **{k: by("all", k) for k in ["Obstructed", "Fades", "Zero"]},
    }


def summary(stage, folder):
    seeds, weeks, profiles = STAGES[stage]
    names = ["R0", "R1", *profiles.split(",")]
    reports = [json.loads((folder / f"{seed}.json").read_text()) for seed in seeds]
    series = hashlib.sha256()
    for seed, r in zip(seeds, reports, strict=True):
        versions = [r[k] for k in ["Master", "Schedule", "Condition", "Engine", "Config", "Odds", "LaneVersion", "Model"]]
        if ((r["Seed"], r["Weeks"]) != (seed, weeks) or set(names) != set(r["Candidates"])
                or versions != ["2", "4", "1", "1", "2", "1", "R1", "p023-route-r3/1"]):
            raise ValueError(f"incomplete or mislabelled report: {seed}")
        series.update(f"{seed} {r['InputSHA']} {r['OddsSHA']} {r['ResultSHA']}\n".encode())
        if r["Candidates"]["R0"] != r["Candidates"]["R1"]:
            raise ValueError(f"R1 outcome feedback: {seed}")
        for name, data in r["Candidates"].items():
            all_horses = data["By"]["all"]
            if (data["Races"] != weeks*14 or sum(data["FavoriteDays"]) != weeks*7
                    or sum(data["FavoriteWeeks"]) != weeks or all_horses["Wins"] != weeks*14
                    or all_horses["Starts"] != r["Candidates"]["R0"]["By"]["all"]["Starts"]):
                raise ValueError(f"incorrect denominators: {seed} {name}")
            if name not in ("R0", "R1") and sum(all_horses[k] for k in ["Outside", "Split", "Held"]) != all_horses["Obstructed"]:
                raise ValueError(f"incomplete route outcomes: {seed} {name}")

    rng = random.Random(76)
    draws = [rng.choices(range(len(seeds)), k=len(seeds)) for _ in range(4000)]
    result = {"Seeds": list(seeds), "Weeks": weeks, "InputsOddsAndR0SHA": series.hexdigest(), "Candidates": {}}
    for name in names:
        rows = [r["Candidates"][name] for r in reports]
        data = combined(rows)
        data["Estimates"] = comparison(rows, [r["Candidates"]["R0"] for r in reports], draws)
        result["Candidates"][name] = data
    with (folder / "summary.json").open("x") as out:
        json.dump(result, out, sort_keys=True, indent=2)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=STAGES)
    parser.add_argument("output", type=Path)
    parser.add_argument("--schedule-cache", type=Path)
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--replay", action="store_true", help="verify saved samples without regenerating")
    parser.add_argument("--summarize", action="store_true", help="combine existing per-master files without rerunning")
    args = parser.parse_args()
    if args.replay:
        verify(args.output.resolve() / args.stage)
        return
    if args.summarize:
        summary(args.stage, args.output.resolve() / args.stage)
        return
    run(args.stage, args.output.resolve() / args.stage,
        args.schedule_cache.resolve() if args.schedule_cache else None, args.jobs)


if __name__ == "__main__":
    main()
