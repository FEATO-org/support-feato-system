"""合成馬主経済を再集計。台帳・期間・対照の不整合があればCSVを作らない。"""
import argparse
import csv
from collections import defaultdict
from hashlib import sha256
from itertools import accumulate, groupby
import json
from math import ceil
from pathlib import Path
from statistics import fmean, median

from run import COHORTS, REFERENCE, VERSIONS, digest


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def total(xs, key):
    return sum(x[key] for x in xs)


def mean(xs):
    return fmean(xs) if xs else None


def ratio(x, n):
    return x/n if n else None


def distribution(xs):
    if not xs:
        return [None]*4
    x = sorted(xs)
    return [fmean(x), x[ceil(.1*len(x))-1], median(x), x[ceil(.9*len(x))-1]]


def columns(key):
    return [f"{key}_{suffix}" for suffix in ("mean", "p10", "median", "p90")]


def turnover(x):
    return x["Buy"]-x["Sell"]


def emission(x):
    return x["Prize"]-x["Paid"]-turnover(x)


def wealth(x):
    return x["Money"]-x["Debt"]


def verify(case, weeks):
    rules = case["Rules"]
    period = case["Periods"][str(weeks)]
    people = period["Accounts"]
    check(len(people) == rules["Accounts"] and period["Ledger"] >= len(people), "account count")
    for key in ("Buy", "Sell", "Prize", "Paid", "Billed", "Bonus"):
        check(total(people, key) == total(case["Weekly"][:weeks], key) ==
              total(period["Months"].values(), key), f"{key}: month/week/account mismatch")
    for a in people:
        check(0 <= a["Count"] <= a["MaxCount"] <= 5 and a["Count"] == a["Purchases"]-a["Sales"],
              "holding mismatch")
        check(a["Attempts"] == a["Purchases"]+a["NoCash"]+a["PastDue"]+a["NoStock"], "demand")
        check(a["Due"] == a["Billed"]-a["Paid"] >= 0 and a["Debt"] == a["Loan"]-a["Repayment"] >= 0,
              "arrears")
        check(a["Bonus"] == (a["Low"]*500+a["High"]*1500 if rules["Bonus"] else 0), "weekly bonus")
        check(wealth(a) == 1000+a["Payout"]-a["Stake"]+emission(a)+a["Bonus"], "ledger")
        check(not rules["Specialist"] or not (a["Loan"] or a["Bets"] or a["Bonus"]), "specialist")
    check(total(people, "Count") <= 40, "stock")


def baseline(rules):
    if rules["Specialist"]:
        return None
    case = "small-off" if rules["Accounts"] == 8 else "off"
    if rules["Market"] != "R4":
        return case+"-"+rules["Market"]
    return case+("-bonus" if rules["Bonus"] else "-limit" if rules["Limit"] else "")


def references(sample, weeks):
    cases = {c["Rules"]["Name"]: c for c in sample["Cases"]}
    for c in cases.values():
        verify(c, weeks)
        ref = baseline(c["Rules"])
        if ref is None:
            continue
        current, prior = [d["Periods"][str(weeks)]["Accounts"] for d in (c, cases[ref])]
        for player, control in zip(current, prior, strict=True):
            if player["Purchases"] == 0:
                for k in ("Money", "Debt", "Loan", "LoanDays", "Repayment", "RoleWeeks",
                          "Bets", "Stake", "Payout", "Bonus", "Insufficient"):
                    check(player[k] == control[k], "nonbuyer changed: "+k)
    if sample["Version"] == "4" and not sample["WinDifferences"]:
        for key in ("off", "bands"):
            check(cases[key]["Periods"][str(weeks)] == cases[key+"-A0"]["Periods"][str(weeks)],
                  "legacy win control differs")
    return cases


def add(tables, name, prefix, header, values):
    check(len(header) == len(values), f"bad columns: {name}")
    rows = tables.setdefault(name, [["cohort", "calendar", "weeks", *header]])
    rows.append([*prefix, *values])


def economy(tables, prefix, samples):
    weeks = prefix[2]
    cases = [references(x, weeks) for x in samples]
    for name in cases[0]:
        group = [cs[name] for cs in cases]
        rules = group[0]["Rules"]
        check(all(c["Rules"] == rules for c in group), "rule drift")
        periods = [c["Periods"][str(weeks)] for c in group]
        accounts = [d["Accounts"] for d in periods]
        people = [a for rows in accounts for a in rows]
        ref = baseline(rules)
        controls = [a for cs in cases for a in cs[ref]["Periods"][str(weeks)]["Accounts"]] if ref else None
        owners = [p for p in people if p["Purchases"]]
        shares = [[a["Prize"]/total(rows, "Prize") for a in rows] for rows in accounts if total(rows, "Prize")]
        sums = "Buy Sell Prize Billed Paid Due Liquidation Purchases Sales Forced Attempts NoCash NoStock PastDue LateWeeks OwnedWeeks".split()
        add(tables, "owners", prefix, ["case", "masters", "players", "interested", "buyers", "forced_players",
            "end_horses", "max_5_players", "net_issued", "prize_masters", "top1_mean", "hhi_mean", *sums],
            [name, len(samples), len(people), sum(p["Target"] > 0 for p in people), len(owners),
             sum(a["Forced"] > 0 for a in owners), total(people, "Count"), sum(p["MaxCount"] == 5 for p in people),
             sum(map(emission, people)), len(shares), mean([max(v) for v in shares]),
             mean([sum(y*y for y in v) for v in shares]), *[total(people, k) for k in sums]])

        financial = "Stake Payout Bonus Low High Active Money Debt Loan LoanDays Repayment RoleWeeks Bets Insufficient Leaves Rejoins".split()
        add(tables, "money", prefix, ["case", "players", "ledger", "negative_net", "cash_lt10",
            "owner_adjusted_net", "ticket_roi", *columns("net"), "min_master_debt", "max_master_debt", *financial],
            [name, len(people), total(periods, "Ledger"), sum(wealth(p) < 0 for p in people),
             sum(p["Money"] < 10 for p in people), sum(wealth(p)+p["Liquidation"]-p["Due"] for p in people),
             ratio(total(people, "Payout"), total(people, "Stake")), *distribution(list(map(wealth, people))),
             min(total(v, "Debt") for v in accounts), max(total(v, "Debt") for v in accounts),
             *[total(people, k) for k in financial]])

        if name in ("bands", "small", "specialist", "crowd", "floor150", "small-floor150",
                    "floor150-bonus", "protected", "buffer100", "small-buffer100",
                    "small-floor150-bonus", "specialist-floor150"):
            for unit, flows in (("week", [w for c in group for w in c["Weekly"][:weeks]]),
                                ("month", [m for p in periods for m in p["Months"].values()])):
                add(tables, "flows", prefix, ["case", "unit", "periods", *columns("owner_net"),
                    *columns("market_sink"), *columns("prize_less_paid")],
                    [name, unit, len(flows), *distribution(list(map(emission, flows))),
                     *distribution(list(map(turnover, flows))), *distribution([x["Prize"]-x["Paid"] for x in flows])])

        if name in ("floor150", "small-floor150", "specialist-floor150", "bands", "specialist", "crowd"):
            policies = defaultdict(list)
            for i, a in enumerate(people):
                if a["Target"]:
                    policies[(a["Policy"], a["Target"])].append((a, wealth(controls[i]) if ref else 1000))
            for (policy, target), members in sorted(policies.items()):
                agents = [x[0] for x in members]
                adjusted = [wealth(a)+a["Liquidation"]-a["Due"]-base for a, base in members]
                add(tables, "strategy", prefix, ["case", "strategy", "target", "players", "bought", "reached_target",
                    "forced", "bought_and_lost", "net_issued", "prize", "collected", "mean_cash_delta", *columns("adj_delta")],
                    [name, policy, target, len(agents), sum(a["Purchases"] > 0 for a in agents),
                     sum(a["MaxCount"] == target for a in agents), sum(a["Forced"] > 0 for a in agents),
                     sum(n < 0 for n in adjusted), sum(map(emission, agents)), total(agents, "Prize"), total(agents, "Paid"),
                     fmean(wealth(a)-base for a, base in members), *distribution(adjusted)])

        if name in ("off", "bands", "floor150", "small-off", "small-floor150", "floor150-bonus", "specialist-floor150"):
            for master, agents in zip(samples, accounts, strict=True):
                add(tables, "masters", prefix, ["case", "seed", "players", "cash", "debt", "ticket_sink", "bonus",
                    "buyers", "forced", "net_issued", "all40_full_net"],
                    [name, master["Seed"], len(agents), total(agents, "Money"), total(agents, "Debt"),
                     total(agents, "Stake")-total(agents, "Payout"), total(agents, "Bonus"),
                     sum(a["Purchases"] > 0 for a in agents), sum(a["Forced"] > 0 for a in agents), sum(map(emission, agents)),
                     sum(w[2]-3 for h in master["Horses"].values() for w in h["Weekly"][:weeks])])


def first_hit(series, threshold):
    return next((i for i, x in enumerate(series, 1) if x >= threshold), len(series)+1)


def recoveries(tables, prefix, horses):
    # W5直前に各1頭を独立に買って保持する勘定。複数人が同じ馬を取れる市場ではない。
    weeks = prefix[2]-4
    for label, scale, fee, cut in [
            ("flat", 2, 3, 30), ("division", 2, 3, 30), ("bands", 2, 3, 30), ("floor150", 2, 3, 30),
            ("floor150", 1, 4, 30), ("bands", 0, 3, 30), ("bands", 1, 3, 30),
            *[("bands", 2, f, 30) for f in (2, 4, 5)], *[("bands", 2, 3, c) for c in (20, 40, 50)]]:
        buckets = defaultdict(list)
        for h in horses:
            price = {"flat":300, "division":350 if h["Division"] == 1 else 250,
                     "bands":h["Band"], "floor150":max(h["Band"], 150)}[label]
            path = list(accumulate(w[scale]-fee for w in h["Weekly"][4:weeks+4]))
            full = first_hit(path, price)
            exit_week = first_hit(path, price-price*(100-cut)//100)
            row = price, path[-1], full, exit_week
            buckets["all"].append(row)
            if label in ("bands", "floor150") and (scale, fee, cut) == (2, 3, 30):
                buckets[str(price)].append(row)
        for bucket, rows in buckets.items():
            price, net, full, sold = zip(*rows)
            values = []
            for seq in (full, sold):
                # 未到達を除いた条件付き中央値ではなく、半数が到達しない時は空欄。
                values.extend([sum(n <= weeks for n in seq),
                               sorted(seq)[ceil(len(seq)/2)-1] if sum(n <= weeks for n in seq)*2 >= len(seq) else None])
            add(tables, "recovery", prefix, ["pricing", "scale", "fee", "cut", "band", "horses", "observed",
                "avg_price", "avg_net_week", "price_over_mean_net", "full_reached", "full_p50", "sale_reached",
                "sale_p50", "sale_by_4", "loss_net", "loss_after_sale"],
                [label, scale, fee, cut, bucket, len(rows), weeks, fmean(price), fmean(net)/weeks,
                 sum(price)*weeks/sum(net) if sum(net) > 0 else None, *values, sum(n <= 4 for n in sold),
                 sum(n < 0 for n in net), sum(n+p*(100-cut)//100 < p for p, n in zip(price, net))])


def static_horses(tables, prefix, samples):
    weeks = prefix[2]
    classes = "First52" if weeks == 52 else "Classes"
    horses = [h for s in samples for h in s["Horses"].values()]
    check(len(horses) == 40*len(samples), "horse total")
    for h in horses:
        for scale in range(3):
            check(sum(x["Prize"][scale] for x in h[classes].values()) == sum(w[scale] for w in h["Weekly"][:weeks]),
                  "class totals differ from weekly prizes")
    check(sum(total(h[classes].values(), "Wins") for h in horses) == 14*weeks*len(samples), "missing finish")
    for div in (1, 2):
        members = [h for h in horses if h["Division"] == div]
        for key in sorted({k for h in members for k in h[classes]}):
            perf = [h[classes][key] for h in members if key in h[classes]]
            prize = [[p["Prize"][j] for p in perf] for j in range(3)]
            race, grade = key.split("/")
            add(tables, "grades", prefix, ["horse_div", "race_div", "grade", "entrants", "starts", "placed", "wins",
                "placed_rate", "basic", "soft", "full", *columns("entrant_starts"), *columns("entrant_placed_rate"),
                *columns("entrant_full_per52")],
                [div, race, grade or "open", len(perf), total(perf, "Starts"), total(perf, "Placed"), total(perf, "Wins"),
                 total(perf, "Placed")/total(perf, "Starts"), *[sum(v) for v in prize],
                 *distribution([p["Starts"] for p in perf]),
                 *distribution([p["Placed"]/p["Starts"] for p in perf]),
                 *distribution([52*p/weeks for p in prize[2]])])
    for scale, fee in ((0, 3), (1, 3), (2, 3), (2, 2), (2, 4), (2, 5), (1, 4)):
        for div in (0, 1, 2):
            selected = [h for h in horses if not div or h["Division"] == div]
            streams = [[w[scale]-fee for w in h["Weekly"][:weeks]] for h in selected]
            net = [sum(v)*52/weeks for v in streams]
            longest = [max((len(list(g)) for loss, g in groupby(seq, lambda x: x < 0) if loss), default=0)
                       for seq in streams]
            starts = [total(h[classes].values(), "Starts") for h in selected]
            placed = [total(h[classes].values(), "Placed") for h in selected]
            add(tables, "horses", prefix, ["scale", "fee", "horse_div", "horses", "total_starts", "placed", "negative",
                *columns("starts"), *columns("placed_rate"), *columns("gross_per52"), *columns("net_per52"),
                *columns("longest_loss"), "longest_max"],
                [scale, fee, div or "all", len(selected), sum(starts), sum(placed), sum(v < 0 for v in net),
                 *distribution(starts), *distribution([p/n for n, p in zip(starts, placed)]),
                 *distribution([x+52*fee for x in net]), *distribution(net), *distribution(longest), max(longest)])
        # 固定保有率。所属別に同じハッシュ順の先頭を使い、未来の成績を使わない。
        for share in ([0, 25, 50, 100] if (scale, fee) == (2, 3) else [100]):
            payouts = []
            for s in samples:
                ids = []
                for div in (1, 2):
                    pool = [h for h, v in s["Horses"].items() if v["Division"] == div]
                    pool.sort(key=lambda h: sha256(f'98/{s["Seed"]}/{h}'.encode()).digest())
                    ids.extend(pool[:len(pool)*share//100])
                payouts.append(sum(w[scale] for h in ids for w in s["Horses"][h]["Weekly"][:weeks]))
            fees = fee*52*40*share//100
            values = [p*52/weeks-fees for p in payouts]
            add(tables, "stock", prefix, ["scale", "fee", "owned_pct", "masters", "gross_per52", "fees_per52",
                "net_min", "net_per52", "net_max"], [scale, fee, share, len(samples), fmean(payouts)*52/weeks, fees,
                                                    min(values), fmean(values), max(values)])
    recoveries(tables, prefix, horses)


def collect(root, cohorts, out):
    tables = {}
    for cohort in cohorts:
        folder = root/cohort
        n, seeds = COHORTS[cohort]
        ref = REFERENCE/f"{cohort}.csv"
        if ref.exists():
            check(ref.read_bytes() == (folder/"manifest.csv").read_bytes(), "changed cohort manifest")
        with (folder/"manifest.csv").open(encoding="utf-8", newline="") as f:
            manifest = list(csv.DictReader(f))
        check([(x["group"], int(x["seed"])) for x in manifest] ==
              [(g, s) for g in ("R00", "A") for s in seeds], "cohort mismatch")
        for group in ("R00", "A"):
            samples = []
            for x in manifest:
                if x["group"] != group:
                    continue
                raw = (folder/f'{group}-{x["seed"]}.json').read_bytes()
                d = json.loads(raw)
                check((digest(raw), d["SourceSHA"], d["FinishSHA"], d["Version"], str(d["Seed"]), d["Weeks"],
                       d["Races"], d["WinDifferences"]) == (x["report_sha256"], x["input_sha256"], x["finish_sha256"],
                       VERSIONS[group], x["seed"], n, 14*n, 0), "input or result changed")
                samples.append(d)
            for w in sorted({52, n}):
                prefix = cohort, group, w
                static_horses(tables, prefix, samples)
                economy(tables, prefix, samples)
    out.mkdir(parents=True, exist_ok=False)
    for name, rows in tables.items():
        with (out/f"{name}.csv").open("x", encoding="utf-8", newline="") as f:
            writer = csv.writer(f, lineterminator="\n")
            for row in rows:
                writer.writerow([round(x, 5) if isinstance(x, float) else x for x in row])
    for cohort in cohorts:
        (out/f"{cohort}.csv").write_bytes((root/cohort/"manifest.csv").read_bytes())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path("tmp/racing/owners"))
    parser.add_argument("--out", type=Path, default=Path("tmp/racing/owners/summary"))
    parser.add_argument("--cohorts", nargs="+", choices=COHORTS, default=list(COHORTS))
    args = parser.parse_args()
    collect(args.root, args.cohorts, args.out)
