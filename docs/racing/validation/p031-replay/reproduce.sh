#!/usr/bin/env bash
# Run inside the retained isolated P3.1 archive. Does not use git or a database.
set -euo pipefail
cd "$(dirname "$0")"
: "${P031_WORKERS:=6}"
mkdir -p cache results
for mode in gen eval mc econ; do
    target=p031
    [[ "$mode" == gen ]] || target="p031-$mode"
    (cd src && go build -mod=readonly -buildvcs=false -trimpath -o "../$mode" "./cmd/$target")
done
seq 25001 25015 | xargs -P "$P031_WORKERS" -I % sh -c './gen -seed "$1" -weeks 520 -out "cache/dev-$1.gob" > "cache/dev-$1.meta"' _ %
train=$(printf 'cache/dev-%d.gob,' {25001..25008})
./eval -train "${train%,}" > results/models-reproduced.json
cmp results/models.json results/models-reproduced.json
./eval -models results/models.json -limit 1456 cache/dev-{25009..25015}.gob > results/selection.jsonl
./eval -models results/models.json cache/dev-{25001..25015}.gob > results/development.jsonl
# These two supplemental files are kept to reproduce the original staged evaluation.
./eval -models results/models.json -names A8,A9 -limit 1456 cache/dev-{25009..25015}.gob > results/mid-short.jsonl
./eval -models results/models.json -names A8,A9 cache/dev-{25001..25015}.gob > results/mid-development.jsonl
./mc -models results/models.json -cut 1000 -workers 4 cache/dev-{25009..25015}.gob > results/mc-pilot.json
./mc -models results/models.json -cut 10000 -workers 4 cache/dev-{25009..25015}.gob > results/mc-final.json
test -s results/frozen.json
seq 31001 31008 | xargs -P "$P031_WORKERS" -I % sh -c './gen -seed "$1" -weeks 520 -out "cache/hold-$1.gob" > "cache/hold-$1.meta"' _ %
./eval -models results/models.json cache/hold-{31001..31008}.gob > results/holdout.jsonl
printf '%s\n' 25001 31001 31002 | xargs -P 3 -I % sh -c './econ -models results/models.json -names A0,A8,A9,B-field -seed "$1" -weeks 520 > "results/econ-$1.json"' _ %
python3 summarize.py
python3 plot_calibration.py
