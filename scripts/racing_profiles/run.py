"""#106 オフライン実験。実番組と金融データを受け取らない。"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

COHORTS = {"pilot": (52, [7301]),
           "dev": (520, [*range(25001, 25016), *range(7302, 7307)]),
           "holdout": (520, list(range(31001, 31009)))}
VERSIONS = {"R00": "4", "R01": "test-106-R01", "R02": "test-106-R02", "R03": "test-106-R03"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cohort", choices=COHORTS)
    parser.add_argument("--jobs", type=int, choices=range(1, 9), default=2)
    parser.add_argument("--root", type=Path, default=Path("tmp/racing/profiles"))
    parser.add_argument("--step", choices=("generate", "replay", "both"), default="both")
    args = parser.parse_args()
    weeks, seeds = COHORTS[args.cohort]
    folder = args.root.resolve()/args.cohort
    folder.mkdir(mode=0o700, parents=True, exist_ok=True)
    cases = [(group, seed) for seed in seeds for group in VERSIONS]
    # 同時起動数はマスター単位で制限し、既存ファイルは上書きしない。
    with TemporaryDirectory(dir=folder) as work:
        for step, package in (("generate", "./domain/racing"), ("replay", "./usecase")):
            if args.step not in ("both", step):
                continue
            exe = Path(work)/step
            subprocess.run(["go", "test", "-mod=readonly", "-c", "-o", exe, package], check=True)

            def execute(case):
                group, seed = case
                name = f"{group}-{seed}"
                source = folder/f"{name}.jsonl.gz"
                result = folder/f"{name}.json"
                command = [exe, f"-profile-seed={seed}", f"-profile-weeks={weeks}"]
                if step == "generate":
                    command.extend(["-test.run=^TestGenerateWeeklyProfile$", f"-profile-group={group}",
                                    f"-profile-out={source}"])
                    output = source
                else:
                    command.extend(["-test.run=^TestReplayWeeklyProfile$", f"-profile-version={VERSIONS[group]}",
                                    f"-profile-input={source}", f"-profile-result={result}"])
                    output = result
                if output.exists():
                    raise FileExistsError(output)
                subprocess.run(command, env={**os.environ, "GOMAXPROCS": "1"}, check=True)
                if not output.stat().st_size:
                    raise ValueError(f"empty output: {output}")
                print(f"{step}: {name}", flush=True)

            with ThreadPoolExecutor(max_workers=args.jobs) as pool:
                list(pool.map(execute, cases))


if __name__ == "__main__":
    main()
