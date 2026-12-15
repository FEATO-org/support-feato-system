"""連系券種のオフライン集計。信頼区間の再抽出単位はユーザーや馬券でなくマスター。"""
import argparse
import collections
import hashlib
import json
import math
import pathlib
import random


def quantile(counts, p):
    rank = math.ceil(sum(counts.values()) * p)
    for value, count in sorted(counts.items()):
        rank -= count
        if rank <= 0:
            return value
    return None


def interval(rows, num, den, scale=100):
    rng = random.Random(73)
    ratios = []
    for _ in range(5000):
        sample = rng.choices(rows, k=len(rows))
        ratios.append(scale * sum(x[num] for x in sample) / sum(x[den] for x in sample))
    ratios.sort()
    return [round(x, 3) for x in (ratios[124], ratios[4874])]


def summarize(directory, seeds, market):
    caps = {"trifecta": ("100", "500", "1000"),
            "quinella": ("100", "200", "250", "500"),
            "exacta": ("100", "250", "400", "500", "1000")}[market]
    digest = hashlib.sha256()
    runs = []
    for seed in seeds:
        raw = (directory / f"{seed}.report").read_bytes()
        run = json.loads(raw)
        assert run["Header"]["Seed"] == seed and run["Races"] == 7280
        assert run["Digests"] == (runs[0]["Digests"] if runs else run["Digests"])
        assert run["ChangedWin"] == 0
        for week in ("52", "520"):
            assert set(run["Cutoffs"][week]) == set(caps)
        runs.append(run)
        digest.update(raw)
    print("seeds", seeds, "report SHA256", digest.hexdigest())
    for weeks in ("52", "520"):
        for cap in caps:
            trials = [x["Cutoffs"][weeks][cap] for x in runs]
            print("weeks", weeks, "cap", cap)
            for key in sorted(trials[0]["Bins"]):
                rows = [x["Bins"][key] for x in trials]
                total = {k: sum(x.get(k, 0) for x in rows) for k in set().union(*rows)}
                n = total["Events"]
                if key == "all":
                    assert total["Hits"] == len(runs) * int(weeks) * 14
                    if market != "trifecta":
                        print("price even/plus1/base90ROI/unroundedROI", total.get("Even", 0),
                              total.get("PlusOne", 0), round(total["Base90Tenths"] * 10 / n, 3),
                              round(total["UnroundedTenths"] * 10 / n, 3))
                print(key, n, total["Hits"], total["AtCap"], total["SafetyClips"],
                      *[round(total[k] * 100 / n, 5) for k in ("Probability", "Hits")],
                      *[round(total[k] * 10 / n, 3) for k in ("ExpectedTenths", "ReturnedTenths")],
                      interval(rows, "ReturnedTenths", "Events", 10))
            for key in sorted(trials[0]["Strategies"]):
                rows = [x["Strategies"][key] for x in trials]
                total = {k: sum(x[k] for x in rows) for k in rows[0] if k not in {"Gross", "AccountROI"}}
                gross = collections.Counter()
                for x in rows:
                    gross.update({int(k): v for k, v in x["Gross"].items()})
                assert total["Hits"] == sum(gross.values())
                assert total["Payout"] == sum(k*v for k, v in gross.items())
                assert total["Available"] == len(runs)*20000 + total["Debt"] + total["Payout"] - total["Stake"]
                assert total["Debt"] == total["Loan"] - total["Repaid"]
                print(key, *[total[k] for k in (
                    "Tickets", "Hits", "Stake", "Payout", "Loan", "Repaid", "Debt", "Available",
                    "Weeks", "RoleWeeks", "Low", "High", "Insufficient")],
                    round(total["Payout"] * 100 / total["Stake"], 3), interval(rows, "Payout", "Stake"),
                    [quantile(gross, p) for p in (.5, .95, .99, 1)])
                if market != "trifecta":
                    roi = collections.Counter(v for x in rows for v in x["AccountROI"])
                    assert sum(roi.values()) == len(runs) * 20
                    print("account", key, "ROI P05/50/95",
                          [round(quantile(roi, p), 3) for p in (.05, .5, .95)],
                          "weekly low/high (%)",
                          [round(total[k] * 100 / total["Weeks"], 3) for k in ("Low", "High")])


if __name__ == "__main__":
    # 既存のファイル名・引数なしの三連単集計を維持し、追加券種は明示指定する。
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=pathlib.Path)
    parser.add_argument("--market", choices=("trifecta", "quinella", "exacta"), default="trifecta")
    args = parser.parse_args()
    cohorts = [range(25001, 25016), range(31001, 31009), range(73001, 73009)]
    if args.market != "trifecta":
        cohorts.append(range(86001, 86009))
    if args.market == "exacta":
        cohorts.append(range(87001, 87009))
    for cohort in cohorts:
        summarize(args.directory, cohort, args.market)
