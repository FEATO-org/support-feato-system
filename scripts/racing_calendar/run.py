"""#91 年間番組比較。空の出力先に架空の番組と集計だけを作る。"""
import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from csv import DictReader
from datetime import date, timedelta
from gzip import decompress
from hashlib import sha256
import json
import os
from pathlib import Path
from statistics import fmean, median, pstdev
import subprocess
from tempfile import TemporaryDirectory

COHORTS = {
    "pilot": (52, [7301]),
    "dev": (520, [*range(25001, 25016), *range(7302, 7307)]),
    "holdout": (520, list(range(31001, 31009))),
}
VERSIONS = {"R00": "4", "A": "test-91-A", "B": "test-91-B"}


def simulate(folder, weeks, cases, step, jobs):
    package = "./domain/racing" if step == "generate" else "./usecase"
    with TemporaryDirectory(dir=folder) as work:
        exe = Path(work)/step
        subprocess.run(["go", "test", "-mod=readonly", "-c", "-o", exe, package], check=True)

        def run(case):
            group, seed = case
            path = folder/f"{group}-{seed}.jsonl.gz"
            report = folder/f"{group}-{seed}.json"
            if step == "replay":
                args = ["-test.run=^TestReplayAnnualCalendar$", f"-calendar-input={path}",
                        f"-profile-result={report}", f"-profile-seed={seed}",
                        f"-profile-version={VERSIONS[group]}", f"-profile-weeks={weeks}"]
            elif group == "R00":
                args = ["-test.run=^TestGenerateWeeklyProfile$", "-profile-group=R00",
                        f"-profile-out={path}", f"-profile-seed={seed}", f"-profile-weeks={weeks}"]
            else:
                args = ["-test.run=^TestGenerateAnnualCalendar$", f"-calendar-version={VERSIONS[group]}",
                        f"-calendar-out={path}", f"-calendar-seed={seed}", f"-calendar-weeks={weeks}"]
            out = report if step == "replay" else path
            if out.exists():
                raise FileExistsError(out)
            subprocess.run([exe, *args], env={**os.environ, "GOMAXPROCS": "1"}, check=True)
            if not out.stat().st_size:
                raise ValueError(f"missing result: {out}")
            print(step, out.name, flush=True)

        with ThreadPoolExecutor(jobs) as pool:
            list(pool.map(run, cases))


def total(rows, key):
    counts = Counter()
    for row in rows:
        counts.update(row[key])
    return counts


def describe(xs):
    return [min(xs), median(xs), max(xs), round(fmean(xs), 5), round(pstdev(xs), 5)]


def summarize(rows):
    quality = [row["Quality"] for row in rows]
    joint = total(rows, "Joint")
    measures = {key: sum(q[key] for q in quality) for key in (
        "AttemptedWeeks", "FullWeeks", "Races", "StandardFields", "EligibilityViolations",
        "RestViolations", "CancelledSlots", "D1Starts", "D2Starts", "FourWeekRuns",
        "AllHorsesRan", "IdenticalFields", "FilliesPlanned", "FilliesHeld")}
    for key in ("GradePlanned", "GradeCounts", "DistanceThresholds", "DistanceGroups",
                "Tracks", "Directions", "RaceDivisions", "Going"):
        measures[key] = total(quality, key)
    for key in ("Repeated", "AboveFour", "GradedAptitude", "GradedStarts",
                "GradedNegative", "S1", "ChallengeFallbacks", "Upsets"):
        measures[key] = sum(row[key] for row in rows)
    if measures["GradePlanned"] != measures["GradeCounts"]:
        raise ValueError("unheld grade")
    measures["BySeries"] = total(rows, "BySeries")
    measures["UpsetsPerMaster"] = describe([row["Upsets"] for row in rows])
    measures["Joint"] = joint
    for field, threshold in (("6", 4), ("8", 6)):
        counts = Counter()
        for q in quality:
            counts.update(q["MaxOverlapBySize"].get(field, {}))
        measures["Overlap"+field] = [sum(n for i, n in counts.items() if int(i) >= threshold),
                                      sum(counts.values())]
    horses = [list(row["Horses"].values()) for row in rows]
    for div in (1, 2):
        cohorts = [[h for h in master if h["Division"] == div] for master in horses]
        graded = [[h["Graded"] for h in group] for group in cohorts]
        trainer_hhi = []
        for group in cohorts:
            trainers = Counter()
            for h in group:
                trainers[h["Trainer"]] += h["Graded"]
            trainer_hhi.append(sum((n/trainers.total())**2 for n in trainers.values()))
        flat = [h for group in cohorts for h in group]
        primary = [[h["Graded"] for h in flat if h["Primary"] == i] for i in range(4)]
        measures[f"D{div}"] = {
            "Starts": describe([h["Starts"] for h in flat]),
            "Graded": describe([h["Graded"] for h in flat]),
            "PerMasterCV": describe([pstdev(g)/fmean(g) for g in graded]),
            "TrainerHHI": describe(trainer_hhi),
            "ByPrimary": [[len(xs), round(fmean(xs), 5)] if xs else [0, None]
                          for xs in primary],
            "Challenges": sum(h["Challenges"] for h in flat),
        }
    for name in ("All", "Graded"):
        quarters, tracks, groups, grades = (Counter() for _ in range(4))
        for key, n in joint.items():
            quarter, grade, div, track, group = key.split("/")
            if not grade and name == "Graded":
                continue
            quarters[quarter] += n
            tracks[track] += n
            groups[group] += n
            grades[grade + "/" + div] += n
        measures[name+"Conditions"] = dict(quarters=quarters, tracks=tracks, groups=groups, grades=grades)
    return measures


def check_calendar(raw, calendar, revision):
    # Goの制約検証とは別に、生成後のID・暦・条件改変や欠落をCSVと直接照合。
    for data in raw.splitlines():
        snapshot = json.loads(data)
        monday = date.fromisoformat(snapshot["Week"][:10])
        year, week, _ = monday.isocalendar()
        thursday = monday + timedelta(days=3)
        due = {i: race for i, race in calendar.items() if int(race["iso_week"]) == week}
        if snapshot["CalendarSHA"] != revision:
            raise ValueError("different annual master")
        for ident, race in zip(snapshot["SeriesIDs"], snapshot["Races"], strict=True):
            if not ident:
                if race["Grade"]:
                    raise ValueError("missing fixed series")
                continue
            x = due.pop(ident)
            day = date.fromisoformat(race["Start"][:10])
            if (day.year != year or day.month != thursday.month
                    or str(day.month) not in x["month"].split("|")
                    or x["grade"] == "G1" and day.day < 8
                    or x["grade"] == "G2" and (day.day < 15) != (thursday.day < 15)
                    or race["FilliesOnly"] or race["FilliesPlanned"] or race["Cancelled"]
                    or (race["Name"], race["Grade"], race["Division"], race["CourseID"], race["Distance"])
                    != (x["name"], x["grade"], int(x["division"]), int(x["course"]), int(x["distance"]))):
                raise ValueError(f"changed fixed terms: {ident} {day}")
        if due:
            raise ValueError(f"missing races: {sorted(due)}")


def collect(folder, seeds, weeks):
    text = Path("domain/racing/testdata/calendar-91.csv").read_text(encoding="utf-8")
    calendar = {r["id"]: r for r in DictReader(text.splitlines())}
    revision = sha256(text.encode()).hexdigest()
    result = {}
    for group, version in VERSIONS.items():
        inputs = {}
        report = {}
        for seed in seeds:
            name = f"{group}-{seed}"
            record = json.loads((folder/f"{name}.json").read_text(encoding="utf-8"))
            raw = decompress((folder/f"{name}.jsonl.gz").read_bytes())
            digest = sha256(raw).hexdigest()
            if group != "R00":
                check_calendar(raw, calendar, revision)
            if (record["Seed"], record["Version"], record["SHA"]) != (seed, version, digest):
                raise ValueError(f"wrong input: {name}")
            inputs[seed] = digest
            if [r["Weeks"] for r in record["Rows"]] != ([52] if weeks == 52 else [520, 52]):
                raise ValueError(f"bad horizons: {name}")
            for row in record["Rows"]:
                q = row["Quality"]
                if q["FullWeeks"] != row["Weeks"] or q["Races"] != row["Weeks"]*14:
                    raise ValueError(f"missing weeks: {name}")
                report.setdefault(row["Weeks"], []).append(row)
        result[group] = {"inputs": inputs, "periods": {n: summarize(rs) for n, rs in report.items()}}
    with (folder/"summary.json").open("x", encoding="utf-8") as out:
        json.dump(result, out, sort_keys=True, ensure_ascii=False, indent=2)
        out.write("\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cohort", choices=COHORTS)
    parser.add_argument("--root", type=Path, default=Path("tmp/racing/calendar"))
    parser.add_argument("--jobs", type=int, choices=range(1, 9), default=2)
    parser.add_argument("--step", choices=("generate", "replay", "summary", "all"), default="all")
    args = parser.parse_args()
    folder = args.root.resolve()/args.cohort
    folder.mkdir(mode=0o700, parents=True, exist_ok=True)
    weeks, seeds = COHORTS[args.cohort]
    cases = [(group, seed) for seed in seeds for group in VERSIONS]
    for step in ("generate", "replay"):
        if args.step in (step, "all"):
            simulate(folder, weeks, cases, step, args.jobs)
    if args.step in ("summary", "all"):
        collect(folder, seeds, weeks)


if __name__ == "__main__":
    main()
