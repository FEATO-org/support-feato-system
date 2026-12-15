#!/usr/bin/env python3
"""SFS #76: 転記用の全分母と再生可能な試験結果をローカルだけに保存する。"""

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
    "screen": (range(25001, 25005), 52, "2-S1,2-S2,2-S3,2-S4,2-S5,2-S6,2-S7,2-S8"),
    "development": (range(25001, 25016), 520, "2-S1,2-S2,2-S3,2-S8"),
    "holdout": (range(31001, 31009), 520, "2-S1,2-S8"),
    "fresh": (range(76001, 76009), 520, "2-S1,2-S8"),
}


def execute(command):
    subprocess.run(command, cwd=ROOT, env=dict(os.environ, GOMAXPROCS="1"), check=True)


def run(stage, folder, cache, jobs):
    folder.mkdir(parents=True, exist_ok=False)
    binary = folder / "route.test"
    execute(["go", "test", "-mod=readonly", "-c", "-o", binary, "./domain/racing"])
    seeds, weeks, profiles = STAGES[stage]

    def one(seed):
        cmd = [binary, "-test.run", "^TestRouteStudy$", "-route-dir", folder,
               "-route-seed", str(seed), "-route-weeks", str(weeks),
               "-route-profiles", profiles]
        if cache and stage != "fresh":
            group = "holdout" if stage == "holdout" else "dev"
            cmd += ["-route-schedule", cache / group / f"R00-{seed}.jsonl.gz"]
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
                 "-run", "^TestRouteSavedReplay$", "-args", "-route-replay", folder,
                 "-route-projection", public])
        execute(["go", "test", "-mod=readonly", "-count=1", "-v", "./interfaces",
                 "-run", "^TestRouteNarrationReplay$", "-args", "-route-public", public])


def totals(rows):
    return {k: (max if k == "MaxLoss" else sum)(row.get(k, 0) for row in rows)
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
    names = ["R00", *profiles.split(",")]
    reports = [json.loads((folder / f"{seed}.json").read_text()) for seed in seeds]
    series = hashlib.sha256()
    for seed, r in zip(seeds, reports, strict=True):
        versions = [r[k] for k in ["Master", "Schedule", "Condition", "Engine", "Config", "Odds", "RouteVersion"]]
        if ((r["Seed"], r["Weeks"]) != (seed, weeks) or set(names) != set(r["Candidates"])
                or versions != ["2", "4", "1", "1", "2", "1", "straight-route-v1"]):
            raise ValueError(f"incomplete or mislabelled report: {seed}")
        series.update(f"{seed} {r['InputSHA']} {r['OddsSHA']}\n".encode())
        for name, data in r["Candidates"].items():
            all_horses = data["By"]["all"]
            if (data["Races"] != weeks*14 or sum(data["FavoriteDays"]) != weeks*7
                    or sum(data["FavoriteWeeks"]) != weeks or all_horses["Wins"] != weeks*14
                    or all_horses["Starts"] != r["Candidates"]["R00"]["By"]["all"]["Starts"]):
                raise ValueError(f"incorrect denominators: {seed} {name}")
            if name != "R00" and sum(all_horses[k] for k in ["Outside", "Split", "Held"]) != all_horses["Obstructed"]:
                raise ValueError(f"incomplete route outcomes: {seed} {name}")

    rng = random.Random(76)
    draws = [rng.choices(range(len(seeds)), k=len(seeds)) for _ in range(4000)]
    result = {"Seeds": list(seeds), "Weeks": weeks, "InputAndOddsSHA": series.hexdigest(), "Candidates": {}}
    for name in names:
        rows = [r["Candidates"][name] for r in reports]
        data = combined(rows)
        data["Estimates"] = comparison(rows, [r["Candidates"]["R00"] for r in reports], draws)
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
    args = parser.parse_args()
    if args.replay:
        verify(args.output.resolve() / args.stage)
        return
    run(args.stage, args.output.resolve() / args.stage,
        args.schedule_cache.resolve() if args.schedule_cache else None, args.jobs)


if __name__ == "__main__":
    main()
