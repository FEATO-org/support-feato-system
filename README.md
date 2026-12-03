# super-feato-bot

コンテナを正式公開するには、GitHub Actions の **Prepare SFS Release (develop only)** を実行し、生成された PR をレビューして main へマージコミットで取り込みます。公開は自動で実行されます。本番デプロイは FEATO インフラ側で行います。GitHub App の設定、Dry-run、再開、Digest 固定の手順は [SFS コンテナリリース運用](docs/release.md) を参照してください。

FEATO競馬の [設計 v0.2](docs/racing/design.md)、[技術設計](docs/racing/architecture.md)、[検証・CLI](docs/racing/validation.md) を参照してください。
