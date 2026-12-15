# 回帰基準と再現方法

[計画](plan.md) / [現行監査](audit.md) / [CLI 互換表](commands.md) / [SQL 試作](sql.md)

**基準は `cd79b169b9d61759eddbf78adfa9629ad101dfe4`。** 2026-12-15、Linux amd64、AMD EPYC 9V74 の共有環境、Go 1.27.4、GOMAXPROCS=2、sqlc v1.31.1。DB はループバックに限定した使い捨ての MariaDB。テスト用パスワード・DSN や実際の入力データは掲載しない。

## 更新前後の差分

| 計測 | 開始時 `79e6ed8` | 基準 `cd79b16` | 追計測 `e843a29` |
| --- | ---: | ---: | ---: |
| Go パッケージ / main | 17 / 7 | 18 / 7 | 18 / 7 |
| 自作本体：ファイル / 行 / 関数・メソッド | 134 / 25,230 / 798 | 135 / 25,390 / 803 | 138 / 25,630 / 813 |
| 自作本体：公開型 / 名前付き interface | 217 / 44 | 217 / 44 | 217 / 45 |
| テスト：ファイル / 行 | 72 / 10,942 | 74 / 11,287 | 77 / 11,898 |
| 生成済み Go：ファイル / 行 | 4 / 802 | 4 / 802 | 4 / 802 |
| 本体の SQL 直接実行 / sqlc 定義 | 169 / 23 | 169 / 23 | 169 / 23 |
| DB なしの statement coverage | 48.6% | 48.9% | 49.9% |

#131 の確認画面変更と #132 の検証用パッケージを取り込んで基準を更新した。さらに #133・#134 統合後の `e843a29d4d10e866d2cfd8002c076845e2515326` で再集計した。通常テストは 226 件中 200 成功・26 skip、vet、build.ci、sqlc diff も成功。server は 8.5% → 28.0%、interfaces は 58.4% → 61.1%。後段の DB・性能・シミュレーション測定値をこの SHA の結果として扱わない。

集計は `go list -mod=readonly -json ./...` の GoFiles / TestGoFiles / XTestGoFiles を対象に、`go list -deps -export -json` とその `-test` 版の型情報で照合。生成物・テストとそれ以外を区別して Go AST の File.End の行番号（空行・コメント含む）、FuncDecl、公開 TypeSpec、InterfaceType を集計した。テスト用パッケージも数える。[型とパッケージ別の集計](types.md)・[SQL 全件](sql-sites.md)は基準 SHA のみ。

## 通常の検証

隔離した checkout で DB の環境変数と長時間試験のフラグを外し、リポジトリ直下から実行。以下は基準 SHA で成功したコマンドの再現例。

```sh
export GOMAXPROCS=2
mkdir -p tmp/p0
go mod verify
go test -mod=readonly -count=1 -json ./... >tmp/p0/tests.jsonl
go test -mod=readonly -count=1 -race ./...
go test -mod=readonly -count=1 -coverprofile=tmp/p0/cover.out ./...
go tool cover -func=tmp/p0/cover.out
go vet -mod=readonly ./...
go build -mod=readonly ./...
go build -mod=readonly -o tmp/p0/ ./cmd/...
go build -o ./tmp/server ./cmd/server
make build.ci
make build
sqlc diff
git diff --exit-code -- db/sqlc
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/release -v
```

- Go のトップレベル試験 216 件中 190 成功・26 skip。25 件は接続設定のない MariaDB 試験、1 件は R01 の長期比較。さらに成功した親 2 件でも、P5 の 4 個・R01 の 15 個の子試験がすべて skip。**通常テスト成功だけでは金融処理を実 DB で検証したことにならない。** race 検出でも同じ制約がある。
- 本体の被覆率はパッケージ別に fgb 100%、racing ドメイン 91.4%、config 82.8%、interfaces 58.4%、usecase 53.0%、migration 28.3%、server 8.5%、racing CLI 2.4%。infrastructure、専用シミュレーター 4 本、model、utility、生成物は 0%。repository と枠連の検証用パッケージは計測対象の文なし。全体は生成物を含むプロファイルで算出。別途行った CLI と DB 試験は合算していない。
- release の Python テストは 60 件成功。`make build` の再生成で追跡差分なし。CI の確認は [監査](audit.md)参照。

## 隔離 DB

### 競走・本人確認

MariaDB 11.8.9 に `db/schema.sql` を適用し、データ行を持たない専用スキーマを試験ごとに用意。スキーマ既定 `utf8mb4_unicode_ci`、接続 `charset=utf8mb4`・`parseTime=true`・`loc=UTC`。試験が要求する DB 名と host の検査は変更しない。CLI もテストとは別の新規スキーマに限定する。

- 接続変数：`SFS_RACING_TEST_DSN`、`SFS_RACING_<用途>_TEST_DSN`（V9、ADMIN、COURSE、DIAGNOSTICS、LEGACY、LEGACY_CAS、LIFECYCLE、PNL、DELIVERY、REMINDER、DM、FINANCE、P5_CATCHUP、P5_SUNDAY、R01_STATE、P4、STANDARD、PROFILE、BATCH、PROMPT）、`SFS_RACING_P5_TEST_DSN_1`〜`4`、`SFS_RACING_R01_TEST_DSN_01`〜`15`。並行する子試験同士で共有しない。
- 下記 2 組の間で ADMIN・DELIVERY・PROMPT のスキーマを新しいものに切り替える。各ログで対象の skip がないことを確認した。

```sh
go test -mod=readonly -count=1 -v -run MariaDB \
  -skip 'Test(RacingAdminDeliveryRetry|RacingWeeklyPages|StandardEditorPrompt)' \
  ./infrastructure ./interfaces
# 上記と独立した空のテスト用スキーマを指定してから実行する。
go test -mod=readonly -count=1 -v \
  -run 'Test(RacingAdminDeliveryRetry|RacingWeeklyPages|StandardEditorPrompt)MariaDB$' \
  ./infrastructure ./interfaces
```

**基準版：26 件中 19 成功・7 失敗。** 失敗は `TestRacingFinanceMariaDB`、`TestRacingP5MariaDBContinuous`（4 条件）、`TestRacingP5MariaDBCatchup`、`TestRacingR01MariaDBStartsEverySlot`（15 条件）、`TestRacingR01StateMariaDB`、`TestRacingP4MariaDB`、`TestStandardRacingSettlementMariaDB`。いずれも 1267、`ascii_bin` と CAST の `utf8mb4_uca1400_ai_ci` の比較を実行できなかった。途中までの集計値が 0 でも正常な監査結果ではない。

**修正版：** [#137](https://github.com/FEATO-org/support-feato-system/pull/137)（`047b03a`）では券 ID と週次キーを `ascii_bin` で照合し、同版 MariaDB で 26 件すべて成功。CLI 監査も 28 口座・328 仕訳で残高/拘束/精算の不一致は各 0 件。#133〜137 の結合確認でも MariaDB 13.0.2 で 26 件と段階移行が成功した。これは修正側での検証結果で、基準版の計測結果とは区別する。以後はこの 7 件の失敗を許容しない。

### 入口からの確認

| 入口 | 結果 |
| --- | --- |
| `racing init -seed 1` → `schedule -week 2027-01-04 -seed 42` | dry-run と実確定で同じ schedule 4。重複確定は終了 1。`operations status` と `trial-report` は正常な JSON。基準版の `finance audit` は詳細を出さず終了 1 |
| `TestDBPasswordMariaDB` | 独立したローカル DB でテスト用の一時資格情報を使い、環境変数とファイル指定の接続を確認。実 Swarm での配布は未確認 |
| `cmd/migration` | MariaDB 13.0.2・mysqldef v0.17.11。`scripts/test-racing-migration.sh` の空・旧・途中・不正データを使った段階移行が成功。正常系は残差なし、不正な準備は 1644 で拒否。イメージ内固定パスだけを一時ディレクトリに置換して Go バイナリを実行し、コンテナ起動は含めていない |

## 決定性と出力

`SFS_RACING_R01_SIMULATION=1 go test -mod=readonly -count=1 -run TestRacingR01SeasonComparison ./usecase` は seed 7301〜7303 × 開始枠 1〜14 × 52 週、42 条件成功。以下の短い CLI 試験は DB/Discord 資格情報を渡さず 2 回ずつ実行。`-workers 1` の試験は 2 回目に 2 を指定した。終了コードはすべて 0、正規化した出力は一致。

| 実行ファイルと引数 | 正規化 SHA-256（先頭 16 桁） |
| --- | --- |
| `racing init -dry-run -seed 1` | `c903d05f7bb99a95` |
| `racing simulate -masters 3 -seeds 2 -weeks 2 -seed 1` | `f94858bf0bd2b13d` |
| 同上に `-p011-candidate` | `8f71f067ac47e902` |
| `racing-engine-sim -seed 1 -weeks 1 -races 20 -comparisons 10 -masters 1` | `4f9367bc8907a78e` |
| 同上で `-masters 2` | `1e41e8d417ee0f9e` |
| `racing-v9-sim -profile V9 -seed 7301 -weeks 2 -masters 2 -workers 1` | `eb3b4c1beab50920` |
| `racing-v9-sim -distribution 10` | `8fe394ff2ea5aae3` |
| `racing-p3-sim -seed 25001 -weeks 2 -masters 2 -workers 1` | `709c5086f62f1df3` |
| `racing-p3-sim -seed 25001 -weeks 2 -masters 1 -workers 1 -economy` | `29241c24883ac666` |

Python 3 で stdout 全体を JSON として読み、複数オブジェクトの場合のみ各行を読んだ配列とする。再帰的に `MasterElapsedMS` / `ScheduleElapsedMS` / `ElapsedMS` だけを除き、`json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':'))` を UTF-8 にして SHA-256 を計算。構造検証 2 条件のみ元のバイト列は経過時間で異なった。比較時は短縮ハッシュだけでなく、改行・配列順・出力先・全フィールドも確認する。

- standard は `-seed 25001 -weeks 1 -source cd79b169b9d61759eddbf78adfa9629ad101dfe4` を指定し、新規の `-dataset` ごとに生成から全 6 モードを 2 回確認。データの SHA-256 は `34c85765e2974c3ed77029b31f18bce8c5a81e5d19ff0ab0ee49b1f0d2c78d8c`。同一パスへの再生成は終了 1。
- [CLI 互換表](commands.md)の help・未知フラグ、seed や apply の不足、負の件数・不正週を確認。構造・engine・V9・P3・standard を長い入力で起動し 150 ms 後に SIGTERM。5 本とも stderr に `context canceled`、終了 1。構造検証は stdout にも途中経過を出した。プロセスが終了したことだけで全 goroutine の join や失敗時の停止順までは保証できない。

### P3 既存集計器を通す

```sh
go build -buildvcs=false -trimpath -o tmp/p0/p3-sim ./cmd/racing-p3-sim
tmp/p0/p3-sim -seed 25001 -masters 15 -weeks 520 -workers 4 >tmp/p0/odds.jsonl
tmp/p0/p3-sim -seed 25001 -masters 1 -weeks 520 -workers 1 -economy >tmp/p0/econ.jsonl
python3 cmd/racing-p3-sim/aggregate.py --odds tmp/p0/odds.jsonl \
  --economy tmp/p0/econ.jsonl --binary tmp/p0/p3-sim \
  --baseline "$(git rev-parse HEAD)" --output tmp/p0/report.json
```

109,200 競走・733,150 出走、経済試験 1,202,051 仕訳。odds を workers=2 にして再実行し、両方の JSONL とも初回とバイト一致。

- odds：`59c66a1e9a1ff2584b81e6baa779aef2483cc9e367d86c42df039b8e3925e526`
- economy：`38b32008c73c066900f416be019ef348faa378262b195eceeb4733ca8403d8af`

[当時の報告](../racing/validation/p03-results.json)は Go 1.27.4 darwin/arm64、baseline_sha は `ccb905a`、記録された 7 ソースのハッシュは `c8760db` と一致する。今回と economy の集計は一致したが、当時の odds は 733,148 出走、UpperLimit 145（今回は 146）で、区分別集計・スコアも異なる。そこで `c8760db15c66292076f4455b091d17fc273254e2` を隔離展開し、同じ Linux amd64 と上記コマンドで全量を再実行した。旧ソースでも両 JSONL の SHA-256 と odds・economy の集計は今回の基準と完全一致した。元の darwin/arm64 環境は再現していないため、差の原因は断定しない。過去の報告を上書きせず、同じ条件で実行した新旧を比較する。

## 性能と合否

`go test -mod=readonly -run '^$' -bench . -benchmem -benchtime=1s -count=5 ./domain/racing`。各行の中央値。処理時間は 5 回の最小〜最大も示す。

| Benchmark | ns/op 中央値（最小〜最大） | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| CertifiedFreeze | 1,235,749（1,062,985〜1,240,736） | 176,556 | 1,032 |
| StandardFreeze/all-markets | 287,008（227,465〜335,677） | 76,655 | 899 |
| StandardFreeze/multi-win | 20,769（19,749〜27,071） | 5,985 | 62 |
| StandardOddsValidation/all-markets | 75,299（69,517〜87,546） | 23,515 | 351 |
| StandardOddsValidation/legacy | 382（376.4〜451.2） | 64 | 1 |

`TestStandardRacingSettlementMariaDB` で監査前に記録された 100 購入の p50/p95/p99 は 5.178/7.818/10.924 ms。20 人の同時購入＋取消は p95 202.544 ms、5 券精算＋再試行は 21.421 ms。ローカル・flush 設定 2・単発のため本番 SLO にせず、修正版で再計測する。

| 判定 | 提案する条件 |
| --- | --- |
| 即時に止める | 監査不一致・二重処理・版/乱数/決定的出力の予期しない差分が 1 件でもある。指定した実 DB 試験が skip。未承認の新しい SQL・逆依存、再生成の差分 |
| 再計測して判断 | 同一環境で親 SHA と候補を交互に 5 回以上取り、処理時間の中央値・割当量または DB p95 が 10% 超悪化したら再実行。再現する場合は原因と許容判断を記録するまで保留。単発の時間差だけでは失敗にしない |
| 被覆率 | 同じ DSN・ビルド条件、同じ集計範囲で全体と変更パッケージの非低下を目標とし、移設で分母が変わる場合は旧新合算で比較。金融・権限・復旧の分岐は比率だけで代替しない |

Docker デーモンと Air、追加の静的解析ツールはこの実行環境になく、2 イメージの実ビルド・Dev Container 起動・ホットリロード・追加解析は未確認。Go ビルドと vet で代替できる範囲だけ確認した。実 Discord、外部運用スクリプト、実データ、本番 DB と配布先は対象外。統合 CLI や sqlc 置換後の試験は各変更時に新旧の二系統で実施する。
