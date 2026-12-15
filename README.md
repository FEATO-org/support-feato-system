# super-feato-bot

コンテナを正式公開するには、GitHub Actions の **Prepare SFS Release (develop only)** を実行し、生成された PR をレビューして main へマージコミットで取り込みます。公開は自動で実行されます。本番デプロイは FEATO インフラ側で行います。GitHub App の設定、Dry-run、再開、Digest 固定の手順は [SFS コンテナリリース運用](docs/release.md) を参照してください。

FEATO競馬の [設計 v0.2](docs/racing/design.md)、[技術設計](docs/racing/architecture.md)、[検証・CLI](docs/racing/validation.md) を参照してください。

## FEATO競馬のF$試験運用

競馬・FGBは既定で無効です。P5の設定、段階的な有効化と停止については [FEATO競馬の運用手順](docs/racing/operations.md) を参照してください。Discordを使う場合は以下を設定します。

| 設定 | 用途 |
| --- | --- |
| `RACING_DISCORD_GUILD_ID` | `GUILD_IDS` 内の1サーバー |
| `RACING_DISCORD_CHANNEL_IDS` | コマンドを許可するチャンネルIDのカンマ区切り |
| `RACING_DISCORD_ROLE_ID` | 任意。権限・チャンネル上書きのない専用ロール。BotにはManage Rolesと上位のロールが必要 |

`/race next` で出走表、`/race bet` で馬番・金額を指定して確認します。本人の馬券は `/race tickets`、FGBの参加・残高・履歴は `/fgb` にあります。ランキングはFGB参加とは別の公開同意制です。

管理者は既存の `RACING_DB_DSN` で読み取り専用の `racing trial-report -week last`、`-week YYYY-MM-DD`（JST月曜）、`-from YYYY-MM-DD -until YYYY-MM-DD`（開始を含み終了を除く）を実行できます。期間省略は累計です。現行オッズ1は購入・換金・外部移転のできないF$での試験運用に限る条件付き採用です。無作為回収率の未達と、単純な人気・階級戦略の偏りを試験レビューで確認します。[P4操作・境界・引き継ぎ](docs/racing/handoff/p04.md)

出走表の調教師IDで `/race trainer id:3` を開くと、担当馬別・条件別の戦績、出遅れや復帰の実績を確認できます。標準型はプラス特性2つ、個性型はプラス3つとマイナス1つを持ちます。個別の特性は非公開です。[調教師の戦績の見方](docs/racing/validation/trainer-profiles.md)

出走表の馬IDで `/race horse id:7` を開くと、近走・序盤の脚質・条件別の成績を見られます。`race-id:2026-12-07/01` を付けると、その競走の発売時点（未発売なら現在までの暫定値）で比較できます。[母数と見方](docs/racing/validation/horse-profiles.md)

## DB接続設定

Bot・競馬管理CLIの `DBPASSWORD` / `DBPASSWORD_FILE` の設定とDocker Swarm Secretへの移行は [DB接続パスワード設定](docs/database-connection.md) を参照してください。
