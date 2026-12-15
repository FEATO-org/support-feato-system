# SFS コンテナリリース運用

SFS の正式コンテナは、リリース準備 Workflow の実行と、生成された PR のレビュー・マージで公開する。本番デプロイは FEATO インフラ側で別途行う。

## 通常リリース

1. 変更を `develop` に集約する。GitHub の **Actions → Prepare SFS Release (develop only) → Run workflow** で、既定ブランチの `develop` と既定モードの `prepare` を選ぶ。通常はそのまま実行できる。GitHub の画面には他のブランチも表示されるが、`develop` 以外を選ぶと停止する。
2. 自動生成された `Release YYYY-MM-DD.N` PR の CI と差分をレビューし、main へ **Create a merge commit** でマージする。Squash、Rebase、Update branch、準備済みブランチへの直接コミットは使わない。
3. **Publish SFS Release (main only)** が main への push を受け、対応するリリース PR を照合する。Job Summary で Git タグ、GitHub Release、GHCR の Digest と可変タグを確認する。

Prepare は実行を開始した develop の SHA を使う。採番は JST の `YYYY-MM-DD.N` で、Git タグ、GitHub Release、GHCR 正式タグ、`deploy/*`、既存 PR、予約を照合し、同日の最大値に 1 を加える。管理用コミットを追加せず、`deploy/<version>` をその SHA から作る。準備後に develop へ入った変更は次回分となる。main とソースツリーが一致すると Job Summary に理由を記録して正常終了する。

CI は Go モジュール、テスト、vet、アプリケーションと本番用イメージのビルド、リリースロジックを検証する。同一リポジトリの deploy ブランチから main への PR では、予約、PR 作成者、head SHA とマージプレビューも照合する。Go バージョンは対象コミットの `.go-version` から取得する。既存 CodeQL の設定は維持する。

## CI の実行条件と確認方法

`CI` は main／develop 宛ての PR と手動実行だけで起動する（[#114](https://github.com/FEATO-org/support-feato-system/pull/114)）。通常マージ後に同じ CI は実行しない。同じ PR の古い run だけをキャンセルし、手動実行は run ID ごとに分ける。Prepare／Publish／Resume の直列化とは別グループ。Workflow 全体にパスフィルターは設けない。

| 対象 | Go ※ | Python（CI・release） | Bot ビルド | Migration ビルド＋MariaDB 13.0.2 |
| --- | --- | --- | --- | --- |
| develop PR: `scripts/release/` 直下の Python のみ（release） | 省略 | 実行 | 省略 | 省略 |
| develop PR: 指定文書、または指定文書＋上記 Python（docs） | 実行 | 実行 | 省略 | 省略 |
| develop PR: Bot 専用 Go（上記との混在可、bot） | 実行 | 実行 | 実行 | 省略 |
| その他の develop PR、main PR、手動実行（full） | 実行 | 実行 | 実行 | 実行 |

※ `.go-version` によるセットアップ、module verify、test、vet、`make build.ci`。文書だけでも #114 の Go・release 検証を残す。公開用イメージは生成しない。

- [分類器](../scripts/ci/plan.py)はイベントの base SHA から読み、PR で変更された場合や初回導入時は full。実際の [merge preview](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request) の SHA・両親をイベントと照合し、第一親からの変更の和集合を使う。改名は削除＋追加。空差分、3,000 パス超、履歴不足、差分取得失敗、symlink、未知のパスは full。比較に PR API のファイル件数や前回 run の結果は使わない。
- 指定文書は `README.md`、`ARCHITECTURE.md`、`EEW.md` と `docs/` 配下の Markdown のみ。Bot の Dockerfile はビルド時にツリーをコピーするが、最終段に渡すのはビルド成果物のみ。現在これらの文書は埋め込み・生成・テスト入力ではない。Bot 専用 Go は `cmd/server`、既知の racing コマンド、`domain/racing`、`domain/fgb`、`interfaces`、`usecase` の許可リストに限る。Migration が読む `cmd/migration`、DB、共有コード、Go 依存、Makefile、Docker 関連、Workflow などは全検証。入力や `go:embed` を追加するときは分類器・テストも見直す。
- `checks` で checkout とビルド環境を共用し、Job Summary に選択理由を記録する。必須名 `verify` は [always() で後続判定](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/troubleshooting-required-status-checks)し、選択と個々の結果を照合する。判定器自体の失敗、結果欠落、想定外の skip、失敗・中断・取消は通さない。旧 run の取消ではなく **最新 SHA** の両チェックを確認する。
- 同一リポジトリの `deploy/*` → main は `release-pr` で base 側の制御スクリプトによる署名済み予約、App、head、プレビューの照合も必須。それ以外はこのジョブの skip が正常。現行 CI には予約済み SHA への信頼できる develop **push** run がない。PR head・手動 run・同名ジョブの成功や同一ツリーだけでは代用せず、リリース PR は必ず full。Publish の固定 SHA 検証、OCI・Digest、Migration 計画、Resume は独立しており、CI の省略条件を使わない。Bot の [Buildx キャッシュ](https://docs.docker.com/build/cache/backends/gha/#scope) は `sfs-ci`、正式公開は `sfs-release`。Migration はこのキャッシュに書き込まない。

### 導入・障害対応

管理者は develop／main の PR 必須化と `verify`（main は `release-pr` も）を確認する。必須名の移行は不要で、`checks` への置換はしない。develop は最新ベース追従を推奨し、main は予約方式のため strict を無効に保つ。直接 push 等の例外時は対象 ref の **Actions → CI → Run workflow** で full を実行し、対象 SHA を確認する。異常時は Job Summary で計画と結果を照合し、必要なら最新 PR の全ジョブを再実行する。手動実行は PR の予約検証を代替しない。切り戻しは CI 変更を revert する通常 PR で行い、予約や公開物は変更しない。

`python3 -B -m unittest discover -s scripts/ci -v` で分類・最終判定を再現できる。[#67](https://github.com/FEATO-org/support-feato-system/issues/67) の旧経路は通常 PR → develop push → リリース PR → main push の 4 回。#114 以降は PR の 2 回で、通常 PR が bot の場合は full がリリース PR の 1 回だけになる（Publish は別）。効果は同種の変更・同じキャッシュ条件で各 run の計画、取消、各ジョブの所要時間を比較する。判定ジョブを含む課金時間は実行回数や個別ステップの秒数とは別に確認する。

## 予約と正式公開の条件

予約は `refs/tags/sfs-release/reservations/<version>` の注釈付き Git タグとして永続化する。予約は対象 SHA、準備時の main、Prepare run・attempt、App の数値 bot ID を記録する。正式 Prepare は予約 JSON に GitHub Artifact Attestation を発行し、CI、公開、再開で署名元 Workflow と develop の ref・SHA を照合する。予約と中止のタグは更新・削除を Ruleset で禁止する。同じバージョンや対象コミットは再予約できない。deploy ブランチの自動削除後も、予約タグ、attestation、マージ済み PR から復元できる。予約タグと GitHub の Attestations は保全する。ビルドの受け渡し用 Artifact が期限切れの場合は Resume で再ビルドする。

公開は main の push と同一のマージ SHA を持つ同一リポジトリの `deploy/<version>` PR を探す。公式 Prepare による署名済み予約、App の bot アカウント ID、予約済み head SHA、実マージ SHA の main への所属を照合する。マージコミットは2親で、第二親は予約済み head、結果のツリーは snapshot と一致し、第一親のツリーは準備時の main と一致する必要がある。PR のタイトルや本文は公開の承認情報に使わない。通常 PR、main への直接 push、未マージの close、外部 fork は公開を開始しない。予約不一致や想定外のマージ方法は停止する。

通常は main のマージコミットを develop に戻す必要がない。Git は元の develop スナップショットをマージの第二親として保持し、次回 PR の変更はその先の差分となる。main 独自の hotfix でツリーが分岐した場合は、通常の PR で develop に反映してから準備する。main に最新状態への追従を必須とする strict status check や線形履歴のルールを追加する場合、この運用との整合を先に確認する。

Prepare、Publish、Resume の実行中の run は共通の concurrency group で直列化する。待機 run の順序は保証されず、後続 run で置き換わる場合がある。未完了予約は新たな準備を止める。マージ済みの正規リリースの公開 run が置き換わった場合は、同じバージョンの Resume を実行する。

## GitHub App の設定

1. FEATO-org の **Settings → Developer settings → GitHub Apps** で既存の **FEATO Release Bot** 登録を確認する。登録済みなら再利用する。未登録なら Organization 所有で作成し、Homepage URL に `https://github.com/FEATO-org`、インストール範囲に **Only on this account** を指定する。Webhook の **Active** を外し、イベント購読と OAuth ユーザー認可を設定しない。
2. **Repository permissions** は Metadata Read-only、Contents Read-only、Pull requests Read and write。その他の Repository 権限と Organization／Account 権限は付けない。**Install App → FEATO-org → Only select repositories** から SFS のみを選ぶ。Ruleset やブランチ保護の bypass には追加しない。
3. SFS の **Settings → Secrets and variables → Actions** で **Variables** に `RELEASE_APP_CLIENT_ID` を登録する。App の **General → Private keys → Generate a private key** で生成した PEM は **Secrets** の `RELEASE_APP_PRIVATE_KEY` に登録する。管理者の端末で入力する場合は `gh secret set RELEASE_APP_PRIVATE_KEY -R FEATO-org/support-feato-system < /path/to/private-key.pem` を使用できる。PEM はアクセス制限された場所で扱い、チャット、ログ、Git、Artifact に転記しない。既存の設定がある場合は所有者・用途を確認する。
4. App の slug が `feato-release-bot` であることを確認する。別 slug の既存 App を再利用する場合は、`scripts/release/control.py` の期待値をレビュー済みの PR で変更してから導入する。Prepare は SFS に限定した短命の Installation Access Token を発行し、要求権限とアカウントを確認する。App のトークンは認証確認と PR 操作に限り、予約、ブランチ作成、CI、公開には `GITHUB_TOKEN` を使う。

秘密鍵の更新時は新しい鍵を発行し、計画されたローテーションで同じ Secret を更新する。Prepare Dry-run の認証成功を確認した後、App の設定で旧鍵を失効させる。

## Dry-run、再開、中止

| 操作 | 実行方法 |
| --- | --- |
| Prepare Dry-run | develop の **Prepare SFS Release** で `dry-run`。App 認証、旧 Workflow、予約、差分、採番と予定 PR を検証する。 |
| Prepare の再開 | develop の同 Workflow で `prepare` と `recovery_version` を指定する。予約時の SHA から不足しているブランチや PR だけを補う。PR 作成の応答が失われた場合は既存 PR を照合する。 |
| Publish Dry-run | main の **Publish SFS Release** で `dry-run` と正規のマージ済み PR の `version` を指定する。元のマージ SHA、既存成果物、旧 Workflow、Go テスト、ビルド、OCI、Release Notes を確認する。 |
| Publish Resume | main の同 Workflow で `resume` と同じ `version` を指定する。公開前に失敗していた場合も、予約と PR から元のマージ SHA を復元する。 |

Dry-run は予約、リモート ref、PR、GHCR 公開、GitHub Release を作成せず、可変タグを更新しない。Prepare Dry-run では認証検証のため App トークンを発行し、ジョブ終了時に失効させる。

マージ前のリリースを中止するには、対象 PR を未マージのまま close する。別の予約を作成した後は古い PR を reopen しない。PR 作成前に放棄が必要になった場合は、管理者が対象予約に対応するオープン PR・マージ・正式成果物がないことを確認し、予約 head SHA を指す `refs/tags/sfs-release/cancelled/<version>` を作成して、バージョン、SHA、理由を運用記録に残す。既存の予約、中止マーカー、正式成果物は保持する。中止した SHA を改めてリリースするには、次の実変更を含む develop スナップショットが必要となる。

## イメージと公開順序

イメージは `ghcr.io/feato-org/support-feato-system` の `linux/amd64`。Buildx は既存 Dockerfile の本番ステージを使い、Git に追跡された対象 SHA のファイルをビルドコンテキストにする。現在の Dockerfile は Discord 用の空の環境変数を宣言している。認証情報は実行時にインフラ側で注入する。

| タグ | 意味 |
| --- | --- |
| `YYYY-MM-DD.N` | 正式イメージ。Git タグと同名。 |
| `sha-<40桁のSHA>` | ソースコミットに対応する正式イメージ。 |
| `latest` | 最新の正式リリースへ移動するタグ。 |
| `main` | 既存のデプロイとの互換用。新方式では最新の正常な正式リリースを参照する。main ブランチへの push で更新される旧方式から切り替わる。 |

テスト成功後、ビルド済みの OCI アーカイブを検査し、同じバイト列を公開ジョブへ渡す。公開ジョブは Git タグを作成し、GHCR へ Digest 指定で manifest を転送する。その manifest を正式タグ、SHA タグに順に設定して Digest を照合し、GitHub Release を公開する。最後に `latest`、`main` を順に更新し、各タグの Digest を確認する。OCI ラベルに source、version、revision を記録する。SBOM と Provenance は、単一 manifest の Digest を維持する配布経路を先に導入するため見送った。attestation を載せた index の転送と Swarm での解決は別途検証する。

GitHub の Git ref 作成は同名 ref があると失敗する。GHCR のタグには、この運用で使える原子的な比較更新がないため、状態を読み直してから書き込み、書き込み後に照合する。リリース中に人や別 Workflow が同じバージョン・SHA・エイリアスを書き換えないようにする。複数タグの更新は個別に行われるため、通信障害時には一時的に Digest がそろわない場合がある。

## マイグレーターイメージ

対象SHAに Dockerfile.migration がある正式版では、同じGHCRパッケージに migration-YYYY-MM-DD.N と migration-sha-<40桁SHA> を公開する。Botの可変タグとは独立させる。PublishのJob Summaryのdigestを記録し、インフラ側では migration-YYYY-MM-DD.N@sha256:<migration-digest> を使用する。マイグレーターの両タグの一致確認をBotの公開処理より先に行う。途中失敗時は同じ版のResumeで不足タグを補い、既存タグの不一致は上書きせず停止する。Dry-runは公開しない。詳細は [マイグレーション設計](database-migration.md#11-正式ghcr公開の実装)。

## GitHub Release Notes

GitHub の自動生成機能に、直前の公開済み正式 Release の Git タグを渡す。そのリリースは Git タグ、正式イメージ、SHA タグ、Release 本文が整合していることを確認する。Git タグだけが残った失敗や Draft／Prerelease は比較対象から除く。正式イメージを取得できる Release の公開を基準とするため、可変タグの反映遅れは復旧対象として個別に扱う。初回は既存の Git タグ `0.1.0` を比較元に使う。Git タグ・Release の履歴が空なら GitHub の初回用の自動生成に任せる。既存履歴があり、適切な基準タグを確認できない場合は停止する。

カテゴリは `.github/release.yml` で管理する。現行の `bug`、`dependencies`、`enhancement`、`documentation` を分類に使う。`feature`、`security` は同名ラベルを追加・付与すると専用カテゴリに入る。ラベルのない PR も「その他」に含める。

## 旧 Workflow と初回導入

Prepare（Dry-run を含む）と Publish の計画・公開直前で、main と develop の `upload.yml` の有無、Actions の Workflow 一覧、リポジトリの未完了 run を確認する。旧ファイルと Workflow が一覧になく、未完了 run もなければ削除済みとして継続する。旧 Workflow の稼働、旧 run の待機・実行、ファイルだけが残る不明状態、API の認証・通信エラーでは停止する。

旧 ID `56448257` の個別 API が 404 の場合は、`gh workflow list --all -R FEATO-org/support-feato-system`、main／develop の Workflow ファイル、`gh run list -R FEATO-org/support-feato-system` またはページネーション付きのリポジトリの runs API と照合する。個別 API の 404 だけから削除や安全性を判断しない。以前の Run `45972888699` はこの個別 API で停止した。旧版を再実行すると旧コミットの Workflow で実行される。

1. この導入 PR を develop へ取り込む。GitHub App と Secrets／Variables を設定し、SFS の **Settings → Rules → Rulesets** で有効なタグ Ruleset を作る。対象は `sfs-release/reservations/*` と `sfs-release/cancelled/*`、ルールは **Restrict updates** と **Restrict deletions**。作成は許可し、bypass は空とする。既存 main／develop の保護は維持する。Workflow 導入後に main 向けの CI の `verify` と `release-pr` を必須チェックに設定する。**Require branches to be up to date before merging** は無効を維持する。通常 PR では `release-pr` ジョブのスキップが成功として扱われる。CodeQL が `disabled_inactivity` の場合、管理者が再有効化して結果を確認する。
2. 本番移行の記録に旧 `upload.yml` と旧手動 **Release SFS** の run、利用可能な再実行、既存の GHCR `:main` Digest、実施者と日時を控える。公開権限を持つ旧 run を停止し、再実行可能なら期限が切れるまで待つか、記録を保全した上で管理者が古い run を削除する。切り替え中も旧 run を再実行しない。実行中確認とレジストリ書き込みの間に旧 run や外部ライターが割り込む競合は、API の読み取りだけでは防げない。SFS の GHCR パッケージで **Manage Actions access** の Write、またはリポジトリからの権限継承を確認する。
3. main 向け導入 PR で今回のリリース基盤だけが変更されることを確認し、通常の PR としてマージする。main と develop の導入前ツリーが一致し、develop に追加変更がなければ develop から main への導入 PR を使える。アプリケーション差分がある場合は、main から導入用ブランチを作りリリース基盤だけを反映する。この場合は初回のみ main の導入履歴を通常の同期 PR で develop に取り込む。新しい Publish で初回の通常 push がスキップされ、旧手動 `release` 選択肢が消えることを確認する。
4. 両ブランチで Workflow 定義が利用可能になった後に、develop の Prepare Dry-run を実行する。両ブランチのツリーが一致すれば正常スキップとなる。実変更が出た最初の通常リリースで Prepare、CI、レビュー・マージを実施し、Git タグ・GHCR・Release を確認する。初回の比較は既存の `0.1.0`。同一ツリーを即時に正式配布する必要がある場合は、通常の変更リリースと分けて承認する。ここで説明する手順には既存 main を直ちに公開する経路がない。
5. 旧 `2026-11-27.1` について Git タグ、GHCR 正式タグ、GitHub Release を確認する。いずれも存在しなければ公開済み・予約済みとして扱わない。成果物があれば、旧 run の SHA・Digest・Release の整合性を調べ、既存成果物を保存したまま承認された移行手順を決める。

正式公開の計画ジョブは下書き Release の参照と保存しない Notes 生成のため `contents: write` を使う。旧 Workflow の照会は `actions: read`、PR 照合は `pull-requests: read` を使う。正式 Prepare ジョブは予約 JSON の署名に `id-token: write` と `attestations: write` を使う。CI と Publish は `attestations: read` で予約の署名を確認する。公開ジョブだけに `packages: write` を付ける。自動公開時の制御スクリプトは push 前の main から読み込み、ビルドは読み取り権限のジョブで行う。公開のための追加手動承認は設けていない。

## 障害時の照合

Job Summary でバージョンと SHA を確認し、予約、PR、Git タグ、GHCR の正式・SHA タグと Digest、GitHub Release、可変タグを照合する。Git タグだけがある場合は同じ SHA でビルドする。正式イメージがある場合は OCI の source・version・revision と Digest を照合して再利用する。GitHub Release や可変タグが欠けていれば同じ内容で補う。古い Release の復旧で `latest`、`main` と GitHub の Latest 表示を巻き戻さない。

SHA／Digest 不一致、未知の可変タグ、API エラーは停止して確認する。リリース PR を squash/rebase で取り込んだ場合や、予約にない SHA をマージした場合は Resume の対象外となる。既存の Git タグ・GHCR・Release を付け替えず、main と develop の差分、どこまで公開されたか、次の正規リリースの対象を管理者が確認する。

## FEATO インフラでのデプロイと切り戻し

本番DBマイグレーションの後続設計は [SFS 本番DBマイグレーション設計](database-migration.md) を参照する（初期実装・正式公開Workflowあり、本番連携未実装）。

現行の `FEATO-org/it-infrastructure-server` は `deploys/app/compose.yml` の `sfs-discord-server` で `ghcr.io/feato-org/support-feato-system:main` を参照している。初回正式公開を確認した後、インフラ側の後続 PR で GitHub Release 記載の参照を使用する。

```yaml
image: ghcr.io/feato-org/support-feato-system:YYYY-MM-DD.N@sha256:<release-digest>
```

`deploys/versions.md` と関連する運用記録に、バージョンと Digest を記録する。Swarm の replicas、リソース制限、`start-first`、`failure_action: rollback` と既存の環境変数は保持する。運用承認後、インフラ側の `deploys/README.md` に従って `script/deploy_swarm.sh` を実行する。このスクリプトは infra、app、system の順でスタックを更新する。`docker service ps app_sfs-discord-server` で更新状態を確認し、サービスのログと Bot の状態を照合する。切り戻す場合はインフラ側の Compose を直前の検証済みバージョンと Digest に戻し、同じ手順で再適用する。初回切り替え前のイメージに戻す必要がある場合は、初回導入時に控えた旧 `:main` の Digest を使用する。

## 参照

- [GitHub App の登録](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app)
- [GitHub App トークン発行 Action](https://github.com/actions/create-github-app-token)
- [GitHub Actions の自動トリガーとトークン](https://docs.github.com/en/actions/concepts/security/github_token)
- [GitHub Artifact Attestations](https://docs.github.com/en/actions/concepts/security/artifact-attestations)
- [GitHub Ruleset のルール](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)
- [過去の GitHub Actions run の再実行](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs)
- [GitHub Releases API と Notes 生成](https://docs.github.com/en/rest/releases/releases#generate-release-notes-content-for-a-release)
- [GitHub Actions の同時実行制御](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency)
- [Docker Buildx の OCI exporter](https://docs.docker.com/build/exporters/oci-docker/)
- [Google Distroless のサポート対象](https://github.com/GoogleContainerTools/distroless#what-images-are-available)。現行の `static-debian11` はサポート対象一覧から外れている。
