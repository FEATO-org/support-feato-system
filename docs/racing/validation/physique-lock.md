# #125 独立群実行前の固定記録

事前計画 SHA-256 は下記のとおり。マスター 7302–7303 各52週で B05 の勝馬変更は
0.5/1/1.5 倍が 16/23/35 戦。生成乱数のキーをマスター版・seed・revision に分けた最終試作で再試験した。
開発 25001–25015 の 109,200 戦では B05 ×1 が 2,653 戦、H/S の各単独が 212/1,052 戦。
H/S 比が既に事前の 1/4 未満であり、都合のよい係数に替えず保留理由が独立群でも続くかを調べる。
主比較は標準 B・B05 ×1、対照は B00–04 ×1・B05-N・H・S（全て ×1）に固定。
価格は r4x1-b-v1。追加の人気別分子、バフ側×ペース×距離の内訳で従来集計が変わらないことを再生で検査する。
方式・強度・判断基準を変える時は未観測の別群が必要。

### 互換確認時の追記（独立評価後）

固定時の engine.go の SHA-256 は `b5127a55ac6a73046a1e4ce9feb3e7d4a963241e17d1f571627587d0316eb370`。
arm64 向けコンパイルで急コーナーの旧版経路が従来の融合積和から別々の乗算と加算になることを確認し、
ゼロ補正では元の積和順序を使うようにした。係数・候補・比較方法の変更はない。
Go 1.27.4 の arm64 逆アセンブルで旧版と同じ FMADDD を確認（実機未実行）。
linux/amd64 では変動試験、小規模2、開発15、独立8の各生 JSON を全て再生成し、
固定時とバイト単位で照合した。下記は再現用の最終 SHA-256：

```text
fc5263b1199a26b73218aff995876b4732272b3a0112b152d2e5de751e1b3908  docs/racing/validation/physique-protocol.md
81baed5efb1c7253d78110c6f29b87ba9f84d2991afba6c36338b9ef4d117296  domain/racing/physique_engine_test.go
7395f73daa823f5387f604f3fd69e896885ca9c8d318df4a2f3b3f9b3c32665d  domain/racing/physique_market_test.go
4d3e27a842b496c229a0d0378004e4397df79ef22921a1785f8132b0c2abfd5e  domain/racing/physique_model_test.go
d254d0fe6fb17ab4ed231407f599b58c708bac140968b94d36a25848c0312315  domain/racing/physique_replay_test.go
42aa50dcc80da7caca50b6335b7fb3e61acf6fec16ea5a104fd743720ff9e6cb  domain/racing/physique_stats_test.go
323db50442facf8e8f4f3b10bae77faebf7ff77cd0949d27e6fce7e836ff248e  domain/racing/engine.go
5175ca61e5bfd3a40f2b70b5198c0ae06a220096709f76405a9c00ffe6310c8d  domain/racing/engine_phases.go
```
