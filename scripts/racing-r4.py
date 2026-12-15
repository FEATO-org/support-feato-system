#!/usr/bin/env python3
"""#102 R4: 既存の序盤・直線の検証入口を組み合わせ、同じ番組で差の差を測る。"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import random
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
STAGES = {
    "screen": (range(25001, 25005), 52),
    "development": ((*range(25001, 25016), *range(7302, 7307)), 520),
    "independent": (range(102001, 102009), 520),
}
VERSIONS = ["2", "4", "1", "1", "2", "1", "R1", "p023-route-r3/1", "p023-integrated-r4/1"]
PAIRS = {"R4": "G3", "R4-L3": "L3"}
NAMES = ["R0", "R1", "G3", "L3", "H", *PAIRS]


def run(command):
    subprocess.run(command, cwd=ROOT, env=dict(os.environ, GOMAXPROCS="1"), check=True)


def validate(r, seed, weeks):
    rows = r["Runs"]
    if ((r["Seed"], r["Weeks"], r["Versions"]) != (seed, weeks, VERSIONS)
            or set(rows) != set(NAMES) or rows["R0"] != rows["R1"]):
        raise ValueError(f"{seed}: 版・対照・候補が一致しません")
    for name, row in rows.items():
        a, d = row["By"]["all"], row["Pair"]
        if not (row["Races"] == weeks * 14 == a["Wins"] == row["By"]["pop/1"]["Starts"]
                and row["Gaps"] + row["Races"] == a["Starts"] == rows["R0"]["By"]["all"]["Starts"]
                and sum(row["By"][f"style/{i}"]["Starts"] for i in range(4)) == a["Starts"]):
            raise ValueError(f"{seed}/{name}: 分母の不整合")
        if name in ("H", *PAIRS) and a["Obstructed"] != a["Outside"] + a["Split"] + a["Held"]:
            raise ValueError(f"{seed}/{name}: 進路内訳の不整合")
        if name in PAIRS:
            h = rows["H"]["By"]["all"]
            if (row["EarlyExtra"] != rows[PAIRS[name]]["EarlyExtra"]
                    or a["Over18"] - h["Over18"] != d["NewSevere"] - d["LostSevere"]
                    or a["Obstructed"] - h["Obstructed"] != d["NewObstruction"] - d["LostObstruction"]):
                raise ValueError(f"{seed}/{name}: 対応差の不整合")


def metrics(row, route):
    """百分率はpt差。率は元の分母ごと復元抽出し、着差・年間勝数は実単位で返す。"""
    a = row["By"]["all"]
    n = row["Races"]

    def pct(num, den):
        return 100 * num, den

    out = {
        "Favorite": pct(row["By"]["pop/1"]["Wins"], n),
        "Top3": pct(row["Top3"], n),
        "Promotion": (row["ChallengeWins"] * 52 * 14, n),
        "Margin": (row["FirstMargin"], n),
        "Large": pct(row["Large"], row["Gaps"]),
        "EightGap": pct(row["Inside"] - row["Outside"], row["Eight"]),
        "Zero": pct(a["Zero"], a["Starts"]),
        "Fades": pct(a["Fades"], a["Starts"]),
        "EarlyExtra": (row["EarlyExtra"], a["Starts"]),
    }
    for i in range(4):
        s = row["By"][f"style/{i}"]
        out[f"Style{i}"] = pct(s["Wins"], s["Starts"])
    for key, wallet in row["Market"]["Strategies"].items():
        if key in ("favorite", "random", "innermost", "outermost") or key.startswith(("public_profile_", "public_front_")):
            out[f"ROI/{key}"] = pct(wallet["Returned"], wallet["Stake"])
    if route:
        # 旧blockedと新しい妨害は別定義。Hのある群だけで直接比較する。
        out["Obstructed"] = pct(a["Obstructed"], a["Starts"])
        out["SeverePerStart"] = pct(a["Over18"], a["Starts"])
        out["SevereShare"] = pct(a["Over18"], a["Obstructed"])
        out["ConstraintShare"] = pct(a["ConstraintOver18"], a["Obstructed"])
    return out


def estimates(reports):
    rng = random.Random(102)
    indices = range(len(reports))
    draws = [indices] + [rng.choices(indices, k=len(indices)) for _ in range(4000)]
    data = {name: [metrics(r["Runs"][name], name == "H" or name in PAIRS) for r in reports]
            for name in NAMES}

    def measure(series):
        return [sum(series[i][0] for i in ids) / sum(series[i][1] for i in ids) for ids in draws]

    def summary(xs):
        vals = sorted(xs[1:])
        return {"value": xs[0], "ci": [vals[int(p*(len(vals)-1))] for p in (.025, .975)]}

    result = {}
    for key in data["H"][0]:
        series = {name: measure([row[key] for row in rows]) for name, rows in data.items() if key in rows[0]}
        if "R1" in series and len(series) != len(NAMES):
            raise ValueError(f"{key}: missing candidate")
        view = {name: summary(xs) for name, xs in series.items()}
        for label, gate in PAIRS.items():
            v = view[label]
            compared = ["R1", gate, "H"] if "R1" in series else ["H"]
            for ref in compared:
                v[f"vs/{ref}"] = summary([x-y for x, y in zip(series[label], series[ref], strict=True)])
            if "R1" in series:
                v["interaction"] = summary([x-g-h+b for x, g, h, b in zip(
                    series[label], series[gate], series["H"], series["R1"], strict=True)])
        result[key] = view
    return result


def aggregate(rows):
    fields = ["Races", "WinnerChanged", "OrderChanged", "ChallengeWins", "ChallengeStarts",
              "DivisionOne", "Eight", "Inside", "Outside", "Gaps", "Large", "ClearOver18", "Top3"]
    totals = {k: sum(r[k] for r in rows) for k in fields}
    totals["Pair"] = {k: sum(r["Pair"][k] for r in rows) for k in rows[0]["Pair"]}
    for key in ["all", "pop/1", *(f"style/{i}" for i in range(4))]:
        totals[key] = {k: (max if k.startswith("Max") else sum)(r["By"][key][k] for r in rows)
                       for k in rows[0]["By"][key]}
    return totals


def reviews(counts, stats, label):
    """警戒線は採用の許可ではない。再現性の失敗と、再現できたモデルの見送りを分ける。"""
    all_horses = counts[label]["all"]
    veto, warnings = [], []
    if all_horses["DirectOver18"] or 20 * all_horses["Over18"] > all_horses["Obstructed"]:
        veto.append("route-loss")
    for key, limit in {"Margin": .25, "Zero": .5, "Large": .5, "Fades": 2, "EightGap": 3}.items():
        if stats[key][label]["vs/R1"]["value"] > limit:
            warnings.append(key)
    for key in stats:
        if key.startswith("ROI/") and stats[key][label]["vs/R1"]["value"] > 5:
            warnings.append(key)
    for i, (low, high) in enumerate([(24, 32), (18, 26), (7, 14), (2, 8)]):
        s = stats[f"Style{i}"][label]
        if not low <= s["value"] <= high or abs(s["vs/R1"]["value"]) > 2:
            warnings.append(f"Style{i}")
    if stats["Promotion"][label]["ci"][0] < 2:
        warnings.append("promotion-uncertain")
    return {"veto": veto, "review": warnings}


def summarize(folder, stage, public):
    seeds, weeks = STAGES[stage]
    reports = [json.loads((folder / f"{s}.json").read_text()) for s in seeds]
    prices, results = hashlib.sha256(), hashlib.sha256()
    for seed, r in zip(seeds, reports, strict=True):
        validate(r, seed, weeks)
        prices.update(f"{seed} {r['InputSHA']} {r['OddsSHA']}\n".encode())
        results.update(f"{seed} {r['ResultsSHA']}\n".encode())
    counts = {n: aggregate([r["Runs"][n] for r in reports]) for n in NAMES}
    if stage == "development":
        # 元のR2開発20マスター、R3-H開発15マスターの結果を別々に照合。
        h15 = sum(r["Runs"]["H"]["By"]["all"]["Over18"] for r in reports[:15])
        if (prices.hexdigest() != "c8f283f7f285ed840551bae12b196a007119da87f66e2fc09c5945fb67489e5f"
                or (counts["G3"]["WinnerChanged"], counts["L3"]["WinnerChanged"], h15) != (739, 638, 8048)):
            raise ValueError("単独試験と入力・価格・結果が一致しません")
    public.write_text(json.dumps([x for r in reports for x in r["Public"]]))
    run(["go", "test", "-mod=readonly", "-count=1", "-v", "./interfaces",
         "-run", "^TestR3NarrationReplay$", "-args", "-r3-public", public])
    stats = estimates(reports)
    checks = {label: reviews(counts, stats, label) for label in PAIRS}
    result = dict(Seeds=list(seeds), Weeks=weeks, Versions=VERSIONS, InputsOddsSHA=prices.hexdigest(),
                  ResultsSHA=results.hexdigest(), Counts=counts, Estimates=stats, Checks=checks)
    with (folder / "summary.json").open("x") as f:
        json.dump(result, f, indent=2, sort_keys=True)
    print(stage, checks)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("stage", choices=STAGES)
    p.add_argument("output", type=Path)
    p.add_argument("--schedule-cache", type=Path)
    p.add_argument("--jobs", type=int, default=2)
    args = p.parse_args()
    required = ["domain/racing/engine_gate_r2_driver_test.go", "domain/racing/engine_route_r3_test.go",
                "interfaces/racing_narration_r3_test.go"]
    if not all((ROOT / path).is_file() for path in required):
        p.error("R4には #170（R2）と #171（R3）の両方が必要です。未統合のため実行しません。")
    if args.jobs < 1:
        p.error("--jobs must be positive")
    folder = args.output.resolve() / args.stage
    folder.mkdir(parents=True, exist_ok=False)
    seeds, weeks = STAGES[args.stage]
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        binary = Path(tmp) / "r4.test"
        run(["go", "test", "-mod=readonly", "-tags=racing_r4", "-c", "-o", binary, "./domain/racing"])
        run([binary, "-test.run", "^TestR4Integration$"])

        def replay(seed):
            cmd = [binary, "-test.run", "^TestR4Study$", "-r4-out", folder / f"{seed}.json",
                   "-r4-seed", str(seed), "-r4-weeks", str(weeks)]
            if args.schedule_cache:
                cmd += ["-r4-cache", args.schedule_cache.resolve() / f"R00-{seed}.jsonl.gz"]
            run(cmd)

        with ThreadPoolExecutor(max_workers=args.jobs) as pool:
            list(pool.map(replay, seeds))
        summarize(folder, args.stage, Path(tmp) / "public.json")


if __name__ == "__main__":
    main()
