# P3.1 比較試験の再現

比較対象はP3の `c8760db15c66292076f4455b091d17fc273254e2`。Go 1.27.4、Python 3.9以上。ソース差分は隔離コピー専用で、正式版には適用しない。元の実行のソース・出力ハッシュ、係数、マスターシード、環境と経過時間は [集計](../p031-results.json) にある。gobの物理ハッシュと実行時間は再実行で変わり得る。専用作業領域に合計数百MBのキャッシュを作る。

リポジトリのルートで以下を実行する。

```sh
scratch=$(mktemp -d)
mkdir "$scratch/src"
cp -R docs/racing/validation/p031-replay/. "$scratch/"
git archive c8760db15c66292076f4455b091d17fc273254e2 | tar -x -C "$scratch/src"
(cd "$scratch/src" && git apply --unidiff-zero "$scratch/experiment.patch")
bash "$scratch/reproduce.sh"
```

スクリプトによる計算はローカルで完結し、実DiscordやDBを利用しない。生キャッシュ、実行ファイル、試験ログは追跡対象外。
