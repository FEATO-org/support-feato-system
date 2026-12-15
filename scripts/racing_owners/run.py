"""#98 馬主経済：#91 の番組生成器と Go テストだけで合成データを再生。"""
import argparse
import csv
import gzip
import hashlib
import json
import os
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from tempfile import TemporaryDirectory

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from racing_calendar.run import VERSIONS, simulate  # noqa: E402

COHORTS = {
    "pilot": (52, range(7301, 7305)),
    "dev": (520, range(25001, 25016)),
    "holdout": (520, range(31001, 31009)),
}
CALENDAR_SHA = {
    "dev": "da80edf7a43585fb1145bf25fda949a6cf4cd99cba31302e7e411fc9aae724c1",
    "holdout": "c28be8713a93a161afb32aa4a2566d52d133061b4d40b68c26a66f4a9771d9d1",
}
REFERENCE = Path("docs/racing/validation/owner-economy")


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def run(args):
    cohort = args.cohort
    weeks, seeds = COHORTS[cohort]
    cases = [(group, seed) for group in ("R00", "A") for seed in seeds]
    folder = args.root.resolve()/cohort
    folder.mkdir(mode=0o700, parents=True, exist_ok=False)
    if args.calendar:
        source = args.calendar.resolve()/cohort
        # #91 の集計が公表値と一致し、選択した各番組も展開後バイト列で一致すること。
        raw = (source/"summary.json").read_bytes()
        if digest(raw) != CALENDAR_SHA.get(cohort):
            raise ValueError("not the published #91 aggregate")
        summary = json.loads(raw)
    else:
        source = folder
        simulate(folder, weeks, cases, "generate", args.jobs)
        summary = None

    with TemporaryDirectory(dir=folder) as work:
        exe = Path(work)/"owners.test"
        subprocess.run(["go", "test", "-mod=readonly", "-c", "-o", exe, "./usecase"], check=True)

        def replay(case):
            group, seed = case
            name = f"{group}-{seed}"
            path = source/f"{name}.jsonl.gz"
            dst = folder/f"{name}.json"
            sha = digest(gzip.decompress(path.read_bytes()))
            if summary and summary[group]["inputs"][str(seed)] != sha:
                raise ValueError(f"wrong schedule digest: {name}")
            subprocess.run([exe, "-test.run=^TestReplayOwnerEconomy$", f"-owner-source-sha={sha}",
                            f"-profile-input={path}", f"-profile-result={dst}", f"-profile-seed={seed}",
                            f"-profile-version={VERSIONS[group]}", f"-profile-weeks={weeks}"],
                           env={**os.environ, "GOMAXPROCS": "1"}, check=True)
            raw = dst.read_bytes()
            row = json.loads(raw)
            if (row["SourceSHA"], row["Seed"], row["Version"], row["Weeks"], row["Races"]) != (
                    sha, seed, VERSIONS[group], weeks, weeks*14):
                raise ValueError(f"incomplete replay: {name}")
            print(cohort, name, flush=True)
            return group, seed, weeks, sha, row["FinishSHA"], digest(raw)

        with ThreadPoolExecutor(args.jobs) as pool:
            records = list(pool.map(replay, cases))
    path = folder/"manifest.csv"
    with path.open("x", encoding="utf-8", newline="") as out:
        writer = csv.writer(out, lineterminator="\n")
        writer.writerow(("group", "seed", "weeks", "input_sha256", "finish_sha256", "report_sha256"))
        writer.writerows(records)
    ref = REFERENCE/f"{cohort}.csv"
    if ref.exists() and path.read_bytes() != ref.read_bytes():
        raise ValueError(f"replay differs from published {cohort} evidence")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cohort", choices=COHORTS)
    parser.add_argument("--root", type=Path, default=Path("tmp/racing/owners"))
    parser.add_argument("--jobs", type=int, choices=range(1, 9), default=2)
    parser.add_argument("--calendar", type=Path, help="optional #91 output root (dev/holdout only)")
    run(parser.parse_args())
