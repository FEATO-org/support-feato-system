"""同じマスター・同じ分母を比較し、未完了の実験を数値化しない。"""
import argparse
from collections import Counter
import gzip
from hashlib import sha256
import json
from pathlib import Path
from statistics import mean, median, pstdev

from run import COHORTS, VERSIONS


def load_case(folder, group, seed, weeks):
    name = folder/f"{group}-{seed}"
    r = json.loads(name.with_suffix(".json").read_bytes())
    if (r["Version"] != VERSIONS[group] or r["MasterSeed"] != seed or
            r["Quality"]["AttemptedWeeks"] != weeks or
            r["SourceSHA"] != sha256(gzip.decompress(name.with_suffix(".jsonl.gz").read_bytes())).hexdigest()):
        raise ValueError(f"document or input mismatch: {name}")
    return r


def totals(items, fields):
    return {k: sum(x[k] for x in items) for k in fields.split()}


def add_maps(values):
    out = Counter()
    for v in values:
        out.update(v)
    return dict(out)


def spread(values):
    x = sorted(values)
    return [x[0], median(x), x[-1]]


def percent(n, d):
    return round(n*100/d, 4) if d else None


def quality(records):
    qs = [r["Quality"] for r in records]
    q = totals(qs, "AttemptedWeeks FullWeeks Races StandardFields D1Starts D2Starts FourWeekRuns "
                   "AllHorsesRan EligibilityViolations RestViolations CancelledSlots FilliesPlanned "
                   "FilliesHeld IdenticalFields")
    q.update(totals(records, "WeeksOverFour RepeatCondition InvalidStarts NonStrictWeeks "
                             "ExposedSlots DelayedShort DelayedInvalid"))
    for k in ("DistanceThresholds", "DistanceGroups", "Directions", "Going", "Tracks", "GradeCounts",
              "GradePlanned", "ComparableBySize", "D1RacesPerWeek", "D1RunsPerWeek", "D2RunsPerWeek"):
        q[k] = add_maps(x[k] for x in qs)
    q["Overlap"] = {size: add_maps(x["MaxOverlapBySize"].get(size, {}) for x in qs)
                    for size in q["ComparableBySize"]}
    q["Hours"] = {h: [sum(r["Hours"][h][i] for r in records) for i in range(3)] for h in records[0]["Hours"]}
    q["Streaks"] = add_maps(r["Streaks"] for r in records)
    gaps = add_maps(r["Gaps"] for r in records)
    q["GapMin"] = min(map(int, gaps))
    q["Gaps"] = [sum(count for minute, count in gaps.items() if a <= int(minute) < b)
                 for a, b in ((1380, 1440), (1440, 2880), (2880, 7201), (7201, float("inf")))]
    q["Upsets"] = [sum(r["Upsets"]) for r in records]
    q["ZeroWinYears"] = sum(v == 0 for r in records for v in r["Upsets"])
    q["Bins"] = {}
    for k in records[0]["Bins"]:
        bins = [r["Bins"].get(k, {}) for r in records]
        q["Bins"][k] = {v: totals([b[v] for b in bins if v in b], "Starts Wins Returned")
                        for v in set().union(*bins)}
    for div in (1, 2):
        horses = [h for r in records for h in r["Horses"].values() if h["Division"] == div]
        q[f"D{div}Range"] = {k: spread(h[k] for h in horses) for k in ("Starts", "Graded", "Longest")}
        q[f"D{div}Range"]["StartSD"] = round(pstdev(h["Starts"] for h in horses), 3)
    return q


def owners(records):
    # 1年保有後の売却は同じ価格×70%。購入、維持費の未収や多重課金は含めない。
    prizes = [v for r in records for h in r["Horses"].values() for v in h["Prizes"]]
    income = [v[2]-3*52 for v in prizes]
    return {"horseYears": len(prizes), "awards": [sum(v[i] for v in prizes) for i in range(3)],
            "annualNetRange": spread(income), "lossPct": percent(sum(x < 0 for x in income), len(income)),
            "recoveredPct": {price: percent(sum(x >= price-price*70//100 for x in income), len(income))
                             for price in (100, 150, 250, 300, 350, 500)},
            "annualNetPerHorse": {fee: round(mean(income)+(3-fee)*52, 3) for fee in (2, 3, 4, 5)}}


def economy(records, mode):
    models = [r["Economy"][mode] for r in records]
    agents = [a for m in models for a in m["Agents"]]
    totals_by_model = totals(models, "Ledger Active Tier1 Tier2")
    cash = [a["Balance"]["Available"] for a in agents]
    values = sorted(a["Balance"]["Available"]-a["Balance"]["Debt"] for a in agents)
    if len(agents) != 100*len(records) or any(a["Balance"]["Held"] for a in agents):
        raise ValueError("unexpected accounts")
    totals_by_model.update(totals(agents, "Stake Payout Loan Repayment Insufficient LoanDays Bets Leaves Rejoins"))
    totals_by_model.update({
        "Visits": {v: totals([m["Visits"][v] for m in models], "Opportunities Bets Insufficient")
                   for v in models[0]["Visits"]},
        "RoleWeeks": sum(a["Role"]["Total"] for a in agents), "Accounts": len(agents),
        "Available": sum(cash), "Debt": sum(a["Balance"]["Debt"] for a in agents),
        "Profit": sum(a["Payout"]-a["Stake"] for a in agents),
        "NetIssue": sum(cash)-len(agents)*1000,
        "Bonus": totals_by_model["Tier1"]*500 + totals_by_model["Tier2"]*1500,
        "NetWorthP10P50P90": [values[len(values)//10], median(values), values[len(values)*9//10]],
        "ROI": percent(totals_by_model["Payout"], totals_by_model["Stake"]),
        "ROIByMaster": spread(percent(sum(a["Payout"] for a in m["Agents"]),
                                     sum(a["Stake"] for a in m["Agents"])) for m in models)})
    if (totals_by_model["Profit"]+totals_by_model["Debt"] != totals_by_model["NetIssue"] or
            totals_by_model["Debt"] != totals_by_model["Loan"]-totals_by_model["Repayment"]):
        raise ValueError("ledger mismatch")
    if mode == "base":
        totals_by_model["Strategy"] = {
            strategy: totals([a for a in agents if a["Strategy"] == strategy], "Stake Payout Insufficient")
            for strategy in {a["Strategy"] for a in agents}}
    return totals_by_model


def summarize(root, cohort):
    weeks, seeds = COHORTS[cohort]
    report = {"cohort": cohort, "seeds": seeds, "weeks": weeks}
    for group in VERSIONS:
        records = [load_case(root/cohort, group, seed, weeks) for seed in seeds]
        # 追加5マスターは番組だけに算入。経済開発群は所定の15マスター。
        econ = records[:15] if cohort == "dev" else records
        report[group] = {
            "dataset": sha256("".join(r["SourceSHA"] for r in records).encode()).hexdigest(),
            "quality": quality(records), "owners": owners(econ),
            "economy": {mode: economy(econ, mode) for mode in ("legacy", "base", "limit", "half")}}
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cohort", choices=COHORTS)
    parser.add_argument("--root", type=Path, default=Path("tmp/racing/profiles"))
    args = parser.parse_args()
    print(json.dumps(summarize(args.root, args.cohort), ensure_ascii=False, sort_keys=True, indent=2))
