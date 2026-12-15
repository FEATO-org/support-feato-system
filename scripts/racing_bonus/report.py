"""週間報奨金の合成リプレイだけを集約。標準出力は検証用 CSV。"""
import csv
import hashlib
import json
import sys
from collections import Counter
from pathlib import Path

P3 = ["random_50", "favorite_50", "outsider_50", "challenge_50",
      "rating_100", "random_300", "intermittent_100"]
PROBES = ["favorite_100", "favorite_300", "roll_restart", "roll_stop",
          "near_base", "near_extra", "stop_goal", "mixed_1000",
          "favorite_1000", "clipped_300", "clipped_1000"]
VERSIONS = {"V0": (0, 0), "V1": (500, 500), "V2": (500, 1500), "V3": (250, 750)}


def check(ok):
    if not ok:
        raise ValueError("合成コホート、分母、仕訳又は報奨内訳が一致しません")


def grant(version, profit):
    low, high = VERSIONS[version]
    return high if profit >= 5000 else low if profit >= 1000 else 0


def quantile(hist, p):
    # 端数切上げの最近順位法。
    n = (sum(hist.values()) * p + 99) // 100
    for key, count in sorted(hist.items()):
        n -= count
        if n <= 0:
            return key
    raise ValueError("empty sample")


def summarize(rows, name, weeks, version, cohort):
    groups = P3 if name == "P3" else [name]
    sums, profits, inclusive, wealth = Counter(), Counter(), Counter(), Counter()
    bonus_means, hit_rates = [], []
    for item in rows:
        local = Counter()
        samples = item["Cutoffs"][str(weeks)][version]
        check(set(samples) == set(P3 + PROBES))
        for group in groups:
            s = samples[group]
            hist = {int(k): v for k, v in s["Profit"].items()}
            check(sum(hist.values()) == s["Eligible"] <= s["Accounts"]*weeks)
            check(sum(k*v for k, v in hist.items()) == s["Payout"]-s["Stake"])
            check(sum(v for k, v in hist.items() if 1000 <= k < 5000) == s["Low"])
            check(sum(v for k, v in hist.items() if k >= 5000) == s["High"])
            check(sum(grant(version, k)*v for k, v in hist.items()) == s["Bonus"])
            check(sum(v for k, v in hist.items() if grant(version, k)) == s["Paid"])
            check(sum(s["Wealth"]) == s["Cash"]-s["Debt"] ==
                  1000*s["Accounts"]+s["Payout"]-s["Stake"]+s["Bonus"])
            check(s["Debt"] == s["Loan"]-s["Repaid"])
            for k, v in hist.items():
                inclusive[k+grant(version, k)] += v
            wealth.update(s["Wealth"])
            profits.update(hist)
            local.update({k: v for k, v in s.items() if type(v) is int})
        if name == "P3":
            check(local["Accounts"] == 100)
        sums.update(local)
        bonus_means.append(local["Bonus"] / local["Eligible"])
        hit_rates.append(100*(local["Low"]+local["High"]) / local["Eligible"])
    n = sums["Eligible"]
    num = sums["Accounts"] * weeks
    data = dict(cohort=cohort, weeks=weeks, version=version, strategy=name, masters=len(rows),
                account_weeks=num, active_weeks=n, low=sums["Low"], high=sums["High"],
                paid=sums["Paid"], ge1000_pct=100*(sums["Low"]+sums["High"])/n,
                ge5000_pct=100*sums["High"]/n, ge1000_min_pct=min(hit_rates),
                ge1000_max_pct=max(hit_rates), bonus=sums["Bonus"],
                per_active=sums["Bonus"]/n, per_account=sums["Bonus"]/num,
                per_active_min=min(bonus_means), per_active_max=max(bonus_means),
                stake=sums["Stake"], payout=sums["Payout"],
                roi_pct=100*sums["Payout"]/sums["Stake"],
                bonus_pct=100*sums["Bonus"]/sums["Stake"],
                pnl=(sums["Payout"]-sums["Stake"])/n,
                incl=(sums["Payout"]-sums["Stake"]+sums["Bonus"])/n,
                loss_pct=100*sum(v for k, v in profits.items() if k < 0)/n)
    for kind, hist in [("profit", profits), ("incl", inclusive), ("wealth", wealth)]:
        for p in (10, 50, 90, 99):
            data[f"{kind}_p{p}"] = quantile(hist, p)
    data.update({key.lower(): sums[key] for key in
                 ("Bets", "Refunds", "Insufficient", "Cash", "Debt", "Loan", "Repaid", "Escaped", "RoleWeeks")})
    return {key: f"{v:.5f}" if isinstance(v, float) else v for key, v in data.items()}


def main():
    if len(sys.argv) != 3:
        raise SystemExit("report.py DEV.jsonl HOLDOUT.jsonl")
    digest = hashlib.sha256()
    writer = None
    for path, cohort, seeds in zip(sys.argv[1:], ("dev", "holdout"),
                                   (range(25001, 25016), range(31001, 31009))):
        raw = Path(path).read_bytes()
        digest.update(raw)
        rows = [json.loads(line) for line in raw.splitlines()]
        check([r["Seed"] for r in rows] == list(seeds))
        check(all(r["Slots"] == 520*14 and r["Cancelled"] == 520*14//113 for r in rows))
        for weeks in (52, 520):
            for name in ["P3", *P3, *PROBES]:
                for version in VERSIONS:
                    data = summarize(rows, name, weeks, version, cohort)
                    if writer is None:
                        writer = csv.DictWriter(sys.stdout, fieldnames=list(data), lineterminator="\n")
                        writer.writeheader()
                    writer.writerow(data)
    print("SHA256:", digest.hexdigest(), file=sys.stderr)


if __name__ == "__main__":
    main()
