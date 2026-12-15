#!/usr/bin/env python3
"""#108 のR0/R1と序盤補正R2の標準番組リプレイ（公開先・DBなし）とマスター単位の区間推定。"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
from pathlib import Path
import random
import subprocess

DEV = tuple(range(25001, 25016)) + tuple(range(7302, 7307))
HOLDOUT = tuple(range(108001, 108009))
COUNT = {"small": 500, "medium": 5000, "long": 7280, "holdout": 7280}
ALL = ("R0", "R1", "G1", "G2", "G3x0.5", "G3", "G3x1.5", "G4", "L2", "L3")
ROOT = Path(__file__).resolve().parents[1]


def run(args):
    out = args.output.resolve()
    stage = args.stage
    target = out / stage
    target.mkdir(parents=True)
    env = dict(os.environ, GOMAXPROCS="1")
    binary = target / "gate-r2.test"
    subprocess.run(["go", "test", "-mod=readonly", "-c", "-o", binary, "./domain/racing"],
                   cwd=ROOT, env=env, check=True)
    if stage == "swap":
        subprocess.run([binary, "-test.run", "^TestGateR2StudySwap$", "-gate-r2-swap-pairs", "2048",
                        "-gate-r2-report", target / "pairs.json"], cwd=ROOT, env=env, check=True)
        return
    seeds = HOLDOUT if stage == "holdout" else DEV
    candidates = args.candidates.split(",") if args.candidates else ALL

    def replay(seed):
        command = [binary, "-test.run", "^TestGateR2Study$", "-gate-r2-seed", str(seed),
                   "-gate-r2-races", str(COUNT[stage]), "-gate-r2-candidates", ",".join(candidates),
                   "-gate-r2-report", target / f"{seed}.json"]
        if args.schedule_cache:
            cache = args.schedule_cache.resolve()
            command += ["-gate-r2-schedule", cache / f"R00-{seed}.jsonl.gz"]
        subprocess.run(command, cwd=ROOT, env=env, check=True)

    with ThreadPoolExecutor(max_workers=args.jobs) as pool:
        list(pool.map(replay, seeds))


def bootstrap(rows, baseline, indices, scale=100):
    """比の差をマスターを単位とする対応付き復元抽出で計算。"""
    def ratio(values, sel):
        num = sum(values[i][0] for i in sel)
        den = sum(values[i][1] for i in sel)
        return scale * num / den if den else None

    sel = range(len(rows))
    estimate = ratio(rows, sel)
    control = ratio(baseline, sel)
    if estimate is None or control is None:
        return None
    values, differences = [], []
    for select in indices:
        value, base = ratio(rows, select), ratio(baseline, select)
        if value is not None and base is not None:
            values.append(value)
            differences.append(value - base)
    if not values:
        return None

    def interval(xs):
        xs.sort()
        return [xs[int(.025 * (len(xs)-1))], xs[int(.975 * (len(xs)-1))]]

    return {"value": estimate, "ci": interval(values), "delta": estimate-control,
            "delta_ci": interval(differences), "n": sum(d for _, d in rows)}


def read_reports(path, stage):
    seeds = HOLDOUT if stage == "holdout" else DEV
    reports = [json.loads((path / stage / f"{seed}.json").read_text()) for seed in seeds]
    names = set(reports[0]["Candidates"])
    if not {"R0", "R1"}.issubset(names):
        raise ValueError("missing R0/R1 controls")
    for seed, report in zip(seeds, reports, strict=True):
        n = COUNT[stage]
        if (report["MasterSeed"] != seed or report["Races"] != n
                or report["MatchedStartAndIndependentEvents"] != n * len(names)
                or set(report["Candidates"]) != names or not report["VerifiedTrialWinPrices"]
                or report["LanePhaseChecks"] != n * (len(names)-1) * 5
                or (report["MasterVersion"], report["ScheduleVersion"], report["ConditionVersion"],
                    report["Engine"], report["EngineConfig"]) != ("2", "4", "1", "1", "2")):
            raise ValueError(f"misaligned or incomplete report for {seed}")
    return reports


def summaries(path, stage):
    reports = read_reports(path, stage)
    m = len(reports)
    rng = random.Random(108)
    draws = [rng.choices(range(m), k=m) for _ in range(4000)]
    control = [row["Candidates"]["R1"] for row in reports]
    output = {
        "Masters": [r["MasterSeed"] for r in reports],
        "Races": sum(r["Races"] for r in reports),
        "MatchedStartAndIndependentEvents": sum(r["MatchedStartAndIndependentEvents"] for r in reports),
        "LanePhaseChecks": sum(r["LanePhaseChecks"] for r in reports),
        "LaneHorseChecks": sum(r["LaneHorseChecks"] for r in reports),
        "InputSHA": {r["MasterSeed"]: r["InputSHA"] for r in reports},
        "OddsSHA": {r["MasterSeed"]: r["OddsSHA"] for r in reports},
        "CampaignSHA": hashlib.sha256(
            "".join(f"{r['MasterSeed']} {r['InputSHA']} {r['OddsSHA']}\n" for r in reports).encode()
        ).hexdigest(),
        "Candidates": {},
    }
    for name in ALL:
        if name not in reports[0]["Candidates"]:
            continue
        profile = [r["Candidates"][name] for r in reports]

        def sample(metric, scale=100):
            return bootstrap([metric(x) for x in profile], [metric(x) for x in control], draws, scale)

        def totals(table, index=None):
            rows = [row[table] if index is None else row[table][index] for row in profile]
            return {
                key: ([sum(row[key][i] for row in rows) for i in range(len(value))]
                      if isinstance(value, list) else sum(row[key] for row in rows))
                for key, value in rows[0].items()
            }

        def extreme_eight(row):
            # 固定頭数なので最内・最外はどちらも一競走につき1出走。
            inner = outer = races = 0
            for key, data in row["GatePrimary"].items():
                field, number, _, _ = map(int, key.split("/"))
                if field != 8:
                    continue
                if number == 1:
                    inner += data["Wins"]
                    races += data["Starts"]
                elif number == 8:
                    outer += data["Wins"]
            return inner-outer, races

        def markets(i):
            def roi(x, key):
                w = x["Markets"][i]["Strategies"].get(key)
                return (w["Returned"], w["Stake"]) if w else (0, 0)

            result = {
                "uniform": sample(lambda x: (x["Markets"][i]["UniformActual"], x["Races"] * 10)),
                "uniform_expected": sample(lambda x: (x["Markets"][i]["UniformExpected"], x["Races"] * 10)),
                "popularity": [],
            }
            for rank in range(1, 9):
                bins = [r["Markets"][i]["Popularity"][rank] for r in profile]
                result["popularity"].append({
                    "starts": sum(b["Stake"] for b in bins)//10, "wins": sum(b["Hits"] for b in bins),
                    "returned": sum(b["Returned"] for b in bins),
                })
            for key in sorted({k for row in profile for k in row["Markets"][i]["Strategies"]}):
                ws = [row["Markets"][i]["Strategies"].get(key) for row in profile]
                result[key] = {
                    "roi": sample(lambda x: roi(x, key)),
                    "stake": sum(w["Stake"] for w in ws if w),
                    "payout": sum(w["Returned"] for w in ws if w),
                    "expected": sum(w["Expected"] for w in ws if w),
                    "balance": sum(w["Balance"]["Available"] for w in ws if w),
                    "accounts": sum(w is not None for w in ws),
                }
            return result

        output["Candidates"][name] = {
            "winner_changed": sum(r["WinnerChanged"] for r in profile),
            "order_changed": sum(r["FinishOrderChanged"] for r in profile),
            "all": totals("All"),
            "first_margin": sample(lambda x: (x["FirstMargin"], x["Races"]), 1),
            "primary": [totals("Primary", i) for i in range(4)],
            "actual": [totals("Actual", i) for i in range(4)],
            "actual_win": [sample(lambda x: (x["Actual"][i]["Wins"], x["Actual"][i]["Starts"])) for i in range(4)],
            "primary_win": [sample(lambda x: (x["Primary"][i]["Wins"], x["Primary"][i]["Starts"])) for i in range(4)],
            "extreme_eight_win_gap": sample(extreme_eight),
            "number": [totals("Number", i) for i in range(1, 9)],
            "field": [totals("Field", i) for i in range(4, 9)],
            "course": [totals("Course", i) for i in range(1, 7)],
            "division": [totals("Division", i) for i in range(1, 3)],
            "distance": [totals("Distance", i) for i in range(4)],
            "fade": sample(lambda x: (x["All"]["Fade"], x["All"]["Starts"])),
            "zero_finish": sample(lambda x: (x["All"]["Zero"][3], x["All"]["Starts"])),
            "early_cost": sample(lambda x: (x["All"]["EarlyCost"], x["All"]["Starts"]), 1),
            "inner_burden": sample(lambda x: (x["All"]["Supplemental"], x["All"]["Starts"]), 1),
            "upsets": sum(sum(r["ChallengeWins"]) for r in profile),
            "challenge_starts": sum(sum(r["ChallengeStarts"]) for r in profile),
            "division_one": sum(sum(r["DivisionOne"]) for r in profile),
            "upsets_per_year": (sample(lambda x: (sum(x["ChallengeWins"]), 10), 1)
                                if stage in {"long", "holdout"} else None),
            "annual_upsets": {r["MasterSeed"]: x["ChallengeWins"] for r, x in zip(reports, profile, strict=True)},
            "market": {str(i): markets(i) for i in range(2)},
        }
    return output


def swaps(path):
    rows = json.loads((path / "swap" / "pairs.json").read_text())
    output = {}
    for field, profiles in rows.items():
        output[field] = {}
        for name, values in profiles.items():
            n = values["Pairs"]

            def paired(total, squares):
                mean = total/n
                error = 1.96 * math.sqrt(max(0, (squares-n*mean**2)/(n-1))/n)
                return {"mean": mean, "ci": [mean-error, mean+error]}

            first, other = values["Inner"], values["Outer"]
            i, o = values["InnerOnlyWins"], values["OuterOnlyWins"]
            output[field][name] = values | {
                "early_delta": paired(other["EarlyRank"]-first["EarlyRank"], values["EarlyRankSquared"]),
                "group_delta": paired(other["GroupRank"]-first["GroupRank"], values["GroupRankSquared"]),
                "win_delta": paired(i-o, i+o),
            }
    return output


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    cmd = parser.add_subparsers(dest="cmd", required=True)
    runner = cmd.add_parser("run")
    runner.add_argument("stage", choices=(*COUNT, "swap"))
    runner.add_argument("output", type=Path)
    runner.add_argument("--schedule-cache", type=Path, help="directory containing optional read-only R00-<seed>.jsonl.gz files for this stage")
    runner.add_argument("--jobs", type=int, choices=(1, 2, 3), default=2)
    runner.add_argument("--candidates", help="holdout candidates frozen before evaluation")
    summarizer = cmd.add_parser("summary")
    summarizer.add_argument("stage", choices=(*COUNT, "swap"))
    summarizer.add_argument("output", type=Path)
    args = parser.parse_args()
    if args.cmd == "run":
        if args.stage == "holdout" and not args.candidates:
            parser.error("freeze the shortlist first and pass --candidates for holdout")
        if args.stage != "holdout" and args.candidates:
            parser.error("--candidates is for the independently evaluated shortlist only")
        run(args)
    else:
        result = swaps(args.output) if args.stage == "swap" else summaries(args.output, args.stage)
        print(json.dumps(result, ensure_ascii=False, indent=2, allow_nan=False))


if __name__ == "__main__":
    main()
