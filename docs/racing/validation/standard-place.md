# 複勝の発売倍率別検証（#72）

**判定：既に試験運用に採用した R4X1/B の設定を維持。** 複勝の均等購入は85.86%、無作為の複勝1点は85.66%で参考帯80〜100%内。一方、単勝との混合は無作為で74.07%、複勝だけを価格順の中央から選ぶと103.73%。全体の平均だけでは偏りを見落とす。ここでは価格変更や運用上の発売開始を行わない。

## 価格と的中

[既存のR4評価](standard-r4.md)と同じ、既観測のマスター51001〜51008、各520週・週14競走を再生成した。マスター版2、番組版3、調子版1、エンジン版1・設定版2、単勝価格版1。未観測の独立検証ではない。各競走で実エンジンの結果とは独立に形式3の価格を凍結し、結果は的中判定にだけ使う。

- `r4x1-b-v1`、digest `23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13`。着順別温度8.5/6.5/7.5。複勝は係数0.925、0.1倍刻み切捨て、上限100.0倍、通常下限1.1倍。共通Qの整数証明で1.1倍が許せなければ1.0倍。
- 予定58,240競走中、全件で証明成立、非発売・単勝変更とも0件。各発売競走で複勝の選択肢数＝頭数、的中数＝対象着順数、各馬のモデル確率和＝対象着順数（誤差≦10⁻¹²）を検査。全体の予測率と実測率が一致するのはこの構造による。較正は価格・確率帯別に見る。
- DIV.1は8頭20,796競走、DIV.2は6頭37,444競走で頭数と階級の違いを分離できない。4・5・7頭は人工データでのみ検査。形式3は4頭で複勝を発売せず分母にも含めない。旧形式2は4頭でも保存済みの2着以内・合計300 F$を維持。

全頭に各10 F$を配分。実回収率は元本込み払戻合計÷購入合計。各段の切り口は重複する。人気は複勝倍率の昇順、同値は買い目キー順。

| 切り口 | 買い目 | 的中 | 予測複勝率 | 実複勝率 | 実回収率 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 全体 | 391,032 | 137,276 | 35.11% | 35.11% | 85.86% |
| DIV.1・8頭 | 166,368 | 62,388 | 37.50% | 37.50% | 85.76% |
| DIV.2・6頭 | 224,664 | 74,888 | 33.33% | 33.33% | 85.93% |
| 1.0倍（元返し） | 9,063 | 8,305 | 96.42% | 91.64% | 91.64% |
| 1.1倍（SFSプラス1） | 27,413 | 21,697 | 84.72% | 79.15% | 87.06% |
| 1.2〜99.9倍 | 353,250 | 107,274 | 29.81% | 30.37% | 85.93% |
| 100.0倍（上限） | 1,306 | 0 | 0.66% | 0% | 0% |
| 最上位 | 58,240 | 42,858 | 76.96% | 73.59% | 88.16% |
| 上下を除く全頭 | 274,552 | 91,778 | 32.18% | 33.43% | 94.69% |
| 最下位 | 58,240 | 2,640 | 7.04% | 4.53% | 41.91% |

全体の購入3,910,320・払戻3,357,315 F$、モデル期待回収率90.72%。実回収率のマスター単位95%区間は83.03〜88.56%。元返し9,063件を仮に一律1.1倍に変えれば同じ的中でこの帯は100.80%となり、しかも共通Qの安全上限を超える。的中は元返しでも `won`、中止返還は `refunded` で別扱い。100倍帯はモデルの期待的中約8.56件に対し0件。将来も当たらないという意味ではない。

## 口座単位の比較

条件ごとに別の160口座（20口座×8系列）。初回付与合計160,000 F$、参加試行90%、各競走の予算は残高に応じて最大1,000 F$、10単位。日次融資、週次返済・負け犬判定を適用し、週間報奨金は含めない。`balance` は無作為選択、V0は単勝1点、V2は最大で単勝3点と複勝2点、V4は最大で単勝2点と他3券種各1点。残高不足時は点数・金額を縮小する。融資は累計、負債・利用可能額は終了時の総額。負け犬期間は最大83,200口座週。

| 条件 | 回収率 | 融資 F$ | 負債 F$ | 利用可能 F$ | 負け犬口座週 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 無作為・V0 | 66.50% | 54,440,374 | 39,650,869 | 0 | 83,115 |
| 無作為・複勝1点 | 85.66% | 47,888,818 | 22,418,857 | 0 | 82,477 |
| 無作為・V2 | 74.07% | 34,017,530 | 26,967,725 | 0 | 83,167 |
| 無作為・V4 | 75.68% | 42,337,223 | 27,787,333 | 0 | 82,763 |
| 最上位・複勝1点 | 88.19% | 28,738,775 | 16,822,660 | 0 | 82,958 |
| 中央・複勝1点 | 103.73% | 43,473,859 | 9,281,212 | 20,610,203 | 70,506 |
| 最下位・複勝1点 | 40.18% | 56,637,188 | 50,263,169 | 0 | 83,195 |
| 最上位から・V2 | 101.38% | 11,446,396 | 1,509,476 | 7,566,342 | 53,558 |

中央は各競走で倍率の低い順に並べた `len/2` 番目（0起点）、同倍率は凍結表の順。上表の「上下を除く全頭」の均等評価とは異なる。この条件で100%を超えたのは8系列中1つで、51006の回収率116.01%・購入総額シェア42.97%。8系列の単純平均は96.87%、中央値95.80%、51006を除く購入額加重では94.48%。全系列の購入額加重95%区間は92.79〜111.02%。比較は実際のプレイヤーの行動予測ではなく、特定条件での通貨の偏りを調べるためのもの。

[発売手順](../operations.md#通常馬券の複数券対応への移行)どおり、採用版とdigest・Guild承認・管理者の明示設定を新規発売時に確認する。試験運用では価格帯別回収率と的中数、資金集中、負債・負け犬期間を併せて確認し、再較正する場合も別の未観測系列で検証・承認する。既発売の価格は変えない。

## 再現

Linux amd64、Go 1.27.4、Python 3.12。生成器は `faab4f9ceeeaf97cf8177ed0585eb241dc06256a`。`-source` はヘッダの来歴であり、コードの切替ではない。`-mode place` は `candidate` の全項目に `place/price/{even,plus-one,regular,cap}` を追加する。区間はマスターごとに8件を復元抽出して10,000回再集計した両側パーセンタイル。少数系列の参考値である。

以前のR4表は同じ58,240競走で391,036買い目・137,278的中・85.82%。今回の差は**4競走の欠落ではなく、買い目が4件、的中が2件少ない**。6頭・8頭のみなら8頭立てが2競走少なく6頭立てが2競走多い構成に相当する。旧手順の `63492bb` から標準データ生成・番組・レースエンジンの該当コードに差分はない。旧手順と同じ `-source` でも再生成し、今回のデータとはヘッダ以外一致したが、旧資料のSHA-256は再現しなかった。旧実行の生データと詳細な実行環境は未確認で、差の原因は特定していない。

seed順の連結SHA-256はJSONLが `00f42adc69e648d73977957f3fa0adb7c48d7a8ce4767c922bf4ed1cec783cc5`、`place` のJSONが `86b33df944f45afe2013c655c79e2139c5e58a9c0e05652ea913b8592d2bc47a`。データはローカルで生成し、コミットしない。

```sh
set -eu
dir=$(mktemp -d)
go build -mod=readonly -o "$dir/sim" ./cmd/racing-standard-sim
for seed in $(seq 51001 51008); do
  data="$dir/$seed.jsonl"
  "$dir/sim" -mode generate -dataset "$data" -seed "$seed" -weeks 520 \
    -source faab4f9ceeeaf97cf8177ed0585eb241dc06256a
  "$dir/sim" -mode place -dataset "$data" -model R4X1 -caps B > "$dir/place-$seed.json"
  for strategy in balance favorite middle longshot; do
    "$dir/sim" -mode candidate-economy -dataset "$data" -model R4X1 -caps B \
      -budget 1000 -strategy "$strategy" > "$dir/$strategy-$seed.json"
  done
done
cat "$dir"/5100*.jsonl | sha256sum
cat "$dir"/place-*.json | sha256sum
python3 - "$dir" <<'PY'
from pathlib import Path
import json, random, statistics, sys

d = Path(sys.argv[1])
def reports(name):
    return [json.loads((d / f"{name}-{i}.json").read_text()) for i in range(51001, 51009)]
def check(rows):
    def roi(xs):
        return 100 * sum(x["Payout"] for x in xs) / sum(x["Stake"] for x in xs)
    rng = random.Random(118)
    ci = sorted(roi(rng.choices(rows, k=8)) for _ in range(10000))
    rates = [roi([x]) for x in rows]
    top = rates.index(max(rates))
    print("ROI, 95%, 平均, 中央値, 最高のseed, 同購入比%, 最高を除外:",
          roi(rows), ci[249], ci[9749], statistics.mean(rates), statistics.median(rates),
          51001 + top, 100*rows[top]["Stake"]/sum(x["Stake"] for x in rows),
          roi(rows[:top]+rows[top+1:]))

prices = reports("place")
assert all(x["Certified"] == x["Races"] == 7280 and not x["Unavailable"] and not x["WinChanged"] for x in prices)
for k in sorted(prices[0]["Bins"]):
    if not k.startswith("place/"):
        continue
    rows = [x["Bins"][k] for x in prices]
    totals = {key:sum(row[key] for row in rows) for key in rows[0]}
    print(k, totals["Events"], totals["Hits"], 100*totals["Probability"]/totals["Events"],
          100*totals["Hits"]/totals["Events"], 100*totals["Payout"]/totals["Stake"])
    if k == "place/all":
        check(rows)
for strategy in ("balance", "favorite", "middle", "longshot"):
    runs = reports(strategy)
    for plan in ("place", "V0", "V2", "V4"):
        groups = [next(s["Agents"] for s in r["Scenarios"] if s["Name"] == plan) for r in runs]
        agents = [a for g in groups for a in g]
        assert all(a["Balance"]["Held"] == 0 and a["Balance"]["Debt"] == a["Loan"] - a["Repayment"]
                   and a["Balance"]["Available"] == 1000 + a["Balance"]["Debt"] + a["Payout"] - a["Stake"] for a in agents)
        print(strategy, plan, sum(a["Loan"] for a in agents), sum(a["Balance"]["Debt"] for a in agents),
              sum(a["Balance"]["Available"] for a in agents), sum(a["Role"]["Total"] for a in agents))
        check([{k:sum(a[k] for a in g) for k in ("Stake","Payout")} for g in groups])
PY
```

隔離DB試験は、空のローカルMariaDB（`sfs_racing_p5_` で始まる専用スキーマに `db/schema.sql` を適用）にのみ `SFS_RACING_PLACE_TEST_DSN` を設定し、`go test -race -mod=readonly -count=1 -v -run '^TestRacingPlaceMariaDB$' ./infrastructure`。13.0.2で旧単勝と複勝8枚、締切、増減額・取消・全取消、同時精算、3頭同時的中と5頭失券、次競走の中止返還、本人週報を確認。最終34仕訳の残高・拘束・精算差異は各0件。
