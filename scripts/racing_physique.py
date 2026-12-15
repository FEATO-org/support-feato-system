"""#125: TestPhysiqueReplay の合成結果を集計。標本単位はマスター。"""
from collections import Counter
import hashlib
import json
from pathlib import Path
import random
from statistics import mean, pstdev
import sys


def table(header, rows):
    print("| " + " | ".join(header) + " |")
    print("|" + "---|" * len(header))
    for row in rows:
        print("| " + " | ".join(str(x) for x in row) + " |")
    print()


def pct(num, den):
    return f"{100 * num / den:.2f}" if den else "―"


def interval(values):
    # 同じ抽出インデックスを全方式で共有する。各マスターは同じ10年。
    rng = random.Random(125)
    n = len(values)
    estimates = sorted(sum(rng.choices(values, k=n)) / n for _ in range(3000))
    return f"{estimates[75]:.2f}–{estimates[2924]:.2f}"


def read(root, seeds, weeks):
    data = []
    for seed in seeds:
        report = json.loads((root / f"{seed}.json").read_bytes())
        if (report["Seed"], report["Weeks"], report["Version"], report["MarketDigest"]) != (
                seed, weeks, "test-125-v1", "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"):
            raise ValueError(f"invalid cohort: {seed}")
        for name, study in report["Studies"].items():
            races = weeks * 14
            if (study["Races"] != races or study["Bins"]["all"]["Wins"] != races
                    or sum(v["ReturnedTenths"] for k, v in study["Bins"].items() if k.startswith("pop/"))
                    != study["Markets"]["win"]["Tenths"] or name == "B00" and study["ChangedWinner"]):
                raise ValueError(f"inconsistent results: {seed} {name}")
        data.append(report)
    return data


def group(studies, name):
    total = Counter()
    for study in studies:
        total.update(study["Bins"].get(name, {}))
    return total


def variation(root):
    data = json.loads((root / "process.json").read_bytes())
    print("## 変動モデルの単独試験\n")
    print("各間隔は40頭 × 4系列 × 初回後520走。混合は23・24・48・72・120・168時間を巡回。"
          "差は末尾52走と冒頭52走の平均乖離差（pt）。初回160走は全モデル・間隔で同じ抽選なので1行のみ。\n")
    rows = []
    for model in ("B", "L0", "slow", "wide"):
        for hours in (["debut"] if model == "B" else []) + [0, 23, 24, 48, 72, 120, 168, 672]:
            key = f"{model}/{hours}"
            v = data[key]
            n = v["N"]
            drift = "―"
            if hours != "debut":
                a, b = data[key + "/first"], data[key + "/last"]
                drift = f"{b['SumX']/b['N']-a['SumX']/a['N']:+.3f}"
            change = f"{v['AbsoluteChange']/v['Changes']:.2f}" if v["Changes"] else "―"
            rows.append([model, hours or "混合", n, f"{v['SumX']/n:+.3f}", pct(v["Within2"], n),
                         pct(v["Over4"], n), v["AtEdge"], drift, change])
    table(["過程", "時間", "走", "平均乖離%", "±2%内%", "4%超%", "端点数", "差", "平均絶対前走比kg"], rows)


def screening(data):
    print("## 7302–7303 各52週の強度比較\n")
    rows = []
    for key in ("B01", "B02", "B03", "B04", "B05"):
        rows.append([key] + [sum(d["Studies"][key+s]["ChangedWinner"] for d in data)
                             for s in ("-x0.5", "", "-x1.5")])
    table(["勝馬変更数／1,456戦", "0.5倍", "1倍", "1.5倍"], rows)


def cohort(data, label):
    print(f"## {label}：{len(data)} マスター × 520週\n")
    records = {name: [d["Studies"][name] for d in data] for name in data[0]["Studies"]}
    target = records["B05"]
    total = sum(s["Races"] for s in target)
    rows = []
    for model, studies in records.items():
        b = group(studies, "all")
        tail = group(studies, "extreme")
        upsets = [sum(s["Upsets"]) / 10 for s in studies]
        flips = [100*s["ChangedWinner"]/s["Races"] for s in studies]
        styles = [group(studies, f"style/{i}") for i in range(4)]
        rows.append([model, sum(s["ChangedWinner"] for s in studies), f"{mean(flips):.2f}", interval(flips),
                     f"{mean(upsets):.2f}", interval(upsets), "／".join(pct(v["Wins"], v["N"]) for v in styles),
                     tail["N"], pct(tail["LargeGap"]-tail["ControlLargeGap"], tail["N"]), pct(b["Fade"], b["N"])])
    print(f"各方式 {total:,} 戦、{group(target,'all')['N']:,} 走。"
          "裾は基準比4%超、Δ大敗は同じ該当馬での勝馬から10馬身以上の割合の B00 差。\n")
    table(["方式", "勝馬変更", "%", "95%区間", "格上勝/年", "95%区間", "序盤脚質勝率%", "裾の走数", "Δ大敗pt", "失速%"], rows)

    rows = []
    for model, studies in records.items():
        markets = [Counter() for _ in range(4)]
        for s in studies:
            for m, kind in zip(markets, ("win", "place", "quinella", "exacta")):
                m.update(s["Markets"][kind])
        fav = [10*s["Accounts"]["favorite"]["FixedTenths"]/s["Races"] for s in studies]
        rows.append([model, *[pct(m["Tenths"], 10*m["N"]) for m in markets],
                     pct(sum(s["Random"] for s in studies), total), f"{mean(fav):.2f}", interval(fav),
                     f"{markets[0]['Brier']/total:.5f}", f"{sum(s['LogLoss'] for s in studies)/total:.5f}"])
    table(["全買い目ROI %", "単勝", "複勝", "馬連", "馬単", "単勝無作為", "単勝人気1", "人気1 95%区間", "Brier", "log loss"], rows)

    rows = []
    for kind in ("win", "place", "quinella", "exacta"):
        m = Counter()
        for s in target:
            m.update(s["Markets"][kind])
        rows.append([kind, m["N"], m["Hits"], f"{m['Brier']/m['N']:.5f}", f"{m['LogLoss']/m['N']:.5f}"])
    table(["B05 二値判定", "買い目", "的中", "Brier", "log loss"], rows)

    rows = []
    for name in ("favorite", "gain", "loss", "near", "gait"):
        for model in ("B00", "B05"):
            ac = [s["Accounts"][name] for s in records[model]]
            rates = [10*a["FixedTenths"]/7280 for a in ac]
            paid = sum(a["Paid"] for a in ac)
            stake = sum(a["Stake"] for a in ac)
            rows.append([name, model, f"{mean(rates):.2f}", interval(rates), f"{min(rates):.2f}–{max(rates):.2f}",
                         pct(paid, stake), stake, paid, sum(a["Balance"]["Available"] for a in ac),
                         sum(a["Balance"]["Debt"] for a in ac)])
    table(["戦略", "方式", "固定%", "95%区間", "マスター範囲", "残高制約%", "購入", "払戻", "最終残高", "債務"], rows)

    print("### 個体分布・条件別（B05）\n")
    rows = []
    for i in (0, 1):
        for sex in ("male", "female", "gelding"):
            kg = [kg for d in data for kg in d["Distributions"][i]["BaseBySex"][sex]]
            rows.append(["なし" if i else "あり", sex, len(kg), f"{mean(kg):.2f}", f"{pstdev(kg):.2f}",
                         min(kg), max(kg)])
    table(["距離相関", "性別", "頭", "基準平均kg", "SD", "最小", "最大"], rows)
    rows = []
    for name, scale in (("KG", 1), ("Change", 1), ("XTenths", 10)):
        counts = Counter()
        for d in data:
            counts.update({int(k): v for k, v in d["Distributions"][0][name].items()})
        n = sum(counts.values())

        def quantile(p):
            cumulative = 0
            for value in sorted(counts):
                cumulative += counts[value]
                if cumulative * 100 >= n * p:
                    return value / scale

        rows.append([name, n, *(quantile(p) for p in (1, 5, 50, 95, 99))])
    table(["当日kg / 前走比kg / 乖離%", "走", "p1", "p5", "p50", "p95", "p99"], rows)

    rests = {k for study in target for k in study["Bins"] if k.startswith("restMinutes/")}
    bands = {"初": Counter(), "23～24h未満": Counter(), "24～48h未満": Counter(),
             "48h～5日": Counter(), "5日超～7日": Counter(), "7日超": Counter()}
    for key in sorted(rests):
        label = key.split("/")[1]
        t = int(label) if label != "debut" else None
        band = ("初" if t is None else "23～24h未満" if t < 1440 else "24～48h未満" if t < 2880
                else "48h～5日" if t <= 7200 else "5日超～7日" if t <= 10080 else "7日超")
        bands[band].update(group(target, key))
    rows = []
    for name, b in bands.items():
        n = b["N"]
        rows.append([name, n, f"{b['SumX']/n:+.3f}" if n else "―", pct(b["Within2"], n), pct(b["Over4"], n),
                     f"{b['AbsoluteChange']/b['Changes']:.2f}" if b["Changes"] else "―"])
    table(["実出走間隔", "走", "平均乖離%", "±2%内%", "4%超%", "平均絶対前走比kg"], rows)

    keys = ["all", "challenge", "division/1", "division/2", "extreme"]
    for prefix in ("distance/", "pop/", "condition/", "kg/", "x/"):
        keys.extend(sorted({k for study in target for k in study["Bins"] if k.startswith(prefix)}))
    rows = []
    for key in keys:
        b = group(target, key)
        n = b["N"]
        rows.append([key, n, pct(b["Wins"], n), pct(b["ReturnedTenths"], 10*n), f"{b['Rank']/n:.2f}",
                     f"{b['Gap']/n:.2f}", f"{b['SumX']/n:+.3f}", pct(b["Within2"], n), pct(b["Fatigue"], n),
                     f"{b['Initial']/n:.1f}", f"{b['Remaining']/n:.1f}"])
    table(["条件", "走", "勝率%", "単勝ROI%", "着順", "馬身", "乖離%", "±2%内%", "疲労%", "初期体力", "残存"], rows)

    rows = []
    for gait in ("ピッチ型", "ややピッチ型", "中間型", "ややストライド型", "ストライド型"):
        row = [gait]
        for i in range(1, 7):
            b = group(target, f"gait/{gait}/course/{i}")
            row.append(f"{pct(b['NewWin']-b['LostWin'],b['N'])} ({b['N']})")
        rows.append(row)
    table(["対B00 勝率差pt (走)", "連邦", "皇国", "八洲", "アメスト", "東亜", "東日本"], rows)

    rows = []
    for gait in ("ピッチ型", "ややピッチ型", "中間型", "ややストライド型", "ストライド型"):
        row = [gait]
        for axis in ("primary", "distance"):
            cells = [group(target, f"gait/{gait}/{axis}/{i}") for i in range(4)]
            row.extend([pct(b["NewWin"]-b["LostWin"], b["N"]) for b in cells])
        rows.append(row)
    table(["対B00 勝率差pt", "逃げ", "先行", "差し", "追込", "短", "マイル", "中", "長"], rows)

    rows = []
    for i, distance in enumerate(("短", "マイル", "中", "長")):
        for pace in ("slow", "middle", "high"):
            row = [distance, pace]
            for name, side in (("H", "light"), ("S", "heavy")):
                b = group(records[name], f"{side}/{pace}/distance/{i}")
                row.extend([b["N"], pct(b["ChangedRank"], b["N"]), pct(b["NewWin"]-b["LostWin"], b["N"])])
            rows.append(row)
    table(["距離", "B00ペース", "軽め走", "H着順変更%", "HΔ勝率pt", "重め走", "S着順変更%", "SΔ勝率pt"], rows)

    rows = []
    for d, s in zip(data, target):
        rows.append([d["Seed"], s["Bins"]["all"]["N"], s["ChangedWinner"], sum(s["Upsets"]),
                     pct(s["Random"], s["Races"]), pct(s["Accounts"]["favorite"]["FixedTenths"], 10*s["Races"]),
                     pct(s["Accounts"]["gait"]["FixedTenths"], 10*s["Races"]), d["SourceSHA"]])
    table(["B05 seed", "走", "勝馬変更", "格上勝", "無作為%", "人気1%", "走法%", "R00 JSONL SHA-256"], rows)


def main(root):
    print("# #125 比較集計\n")
    print("[判定・集計定義と再現方法](physique.md)。合成実験のみ。区間はマスター復元抽出3,000回。\n")
    variation(root)
    screening(read(root, (7302, 7303), 52))
    for label, seeds in (("開発", range(25001, 25016)), ("独立", range(31001, 31009))):
        cohort(read(root, seeds, 520), label)
    digest = hashlib.sha256()
    for name in ["process", 7302, 7303, *range(25001, 25016), *range(31001, 31009)]:
        digest.update((root / f"{name}.json").read_bytes())
    print(f"過程・小規模・開発・独立の順に連結した JSON の SHA-256：{digest.hexdigest()}")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
