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
        denominator = sum(x[den] for x in sample)
        if denominator:
            ratios.append(scale * sum(x[num] for x in sample) / denominator)
    # ある確率帯に該当するマスターが少なく、分母0の再抽出があれば区間を断定しない。
    if len(ratios) != 5000:
        return None
    ratios.sort()
    return [round(x, 3) for x in (ratios[124], ratios[4874])]


def summarize(directory, seeds, market, four_stress=False):
    caps = {"trifecta": ("100", "500", "1000"),
            "quinella": ("100", "200", "250", "500"),
            "exacta": ("100", "250", "400", "500", "1000"),
            "wide": ("100", "250"),
            "trio": ("100", "250", "500", "1000")}[market]
    cutoffs = ("52",) if four_stress else ("52", "520")
    digest = hashlib.sha256()
    runs = []
    for seed in seeds:
        raw = (directory / f"{seed}.report").read_bytes()
        run = json.loads(raw)
        assert run["Header"]["Seed"] == seed and run["Races"] == int(cutoffs[-1])*14
        assert run["Header"]["SourceSHA"].startswith("wide-four/") == four_stress
        assert run["Digests"] == (runs[0]["Digests"] if runs else run["Digests"])
        assert run["ChangedWin"] == 0
        for week in cutoffs:
            assert set(run["Cutoffs"][week]) == set(caps)
        runs.append(run)
        digest.update(raw)
    print("seeds", seeds, "report SHA256", digest.hexdigest())
    for weeks in cutoffs:
        for cap in caps:
            trials = [x["Cutoffs"][weeks][cap] for x in runs]
            print("weeks", weeks, "cap", cap)
            for key in sorted(set().union(*(x["Bins"] for x in trials))):
                # 希少な帯を持たないマスターも0件として再抽出する。
                rows = [collections.Counter(x["Bins"].get(key, {})) for x in trials]
                total = {k: sum(x.get(k, 0) for x in rows) for k in set().union(*rows)}
                n = total["Events"]
                if key == "all":
                    wins = 3 if market == "wide" else 1
                    assert total["Hits"] == len(runs) * int(weeks) * 14 * wins
                    if market == "trio":
                        assert total["OrderedComparisons"] == 6 * n
                        print("ordered comparisons, above trifecta 100/500 (abort on >1000)",
                              total["OrderedComparisons"], total.get("AboveTrifecta100", 0),
                              total.get("AboveTrifecta500", 0))
                    if market in {"wide", "trio"}:
                        print("floor 1.0/Q, forced 1.1 ROI",
                              *[round(total[k] * 10 / n, 3) for k in ("NoPlusOneTenths", "ForcedPlusOneTenths")])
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
                total = {k: sum(x.get(k, 0) for x in rows) for k in rows[0] if k not in {"Gross", "AccountROI"}}
                if market == "trio" and key == "joint":
                    print("joint races, 4 and 5 simultaneous wins, maximum combined payout",
                          sum(r["JointRaces"] for r in rows), sum(r.get("JointFourWins", 0) for r in rows),
                          sum(r.get("JointFiveWins", 0) for r in rows), max(r.get("JointMax", 0) for r in rows))
                if market == "wide" and key.startswith("threePairs"):
                    print("simultaneous races, triple wins, maximum combined payout",
                          sum(r["ThreePairRaces"] for r in rows), sum(r.get("ThreePairWins", 0) for r in rows),
                          max(r.get("ThreePairMax", 0) for r in rows))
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
    parser.add_argument("--market", choices=("trifecta", "quinella", "exacta", "wide", "trio"), default="trifecta")
    parser.add_argument("--four-stress", action="store_true", help="ワイド・三連複用の合成4頭立て・52週")
    args = parser.parse_args()
    if args.four_stress and args.market not in {"wide", "trio"}:
        parser.error("--four-stress requires --market wide or trio")
    cohorts = [range(25001, 25016), range(31001, 31009), range(73001, 73009)]
    if args.market != "trifecta":
        cohorts.append(range(86001, 86009))
    if args.market in {"exacta", "wide", "trio"}:
        cohorts.append(range(87001, 87009))
    if args.market in {"wide", "trio"}:
        cohorts.append(range(88001, 88009))
    if args.market == "trio":
        cohorts.append(range(89001, 89009))
    if args.four_stress:
        cohorts = cohorts[-1:]
    for cohort in cohorts:
        summarize(args.directory, cohort, args.market, args.four_stress)
