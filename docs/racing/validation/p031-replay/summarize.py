"""Aggregate only synthetic racing output. Run from tmp/racing/p031."""
from collections import defaultdict, Counter
from pathlib import Path
from statistics import median
from itertools import groupby
import hashlib
import json
import random
import re
import shutil

RESULTS = Path("results")
CACHE = Path("cache")
DOCS = Path("docs/racing/validation")
DOCS.mkdir(parents=True, exist_ok=True)

def load(file):
    return json.loads(Path(file).read_text())

def records(file):
    return [json.loads(line) for line in (RESULTS / file).read_text().splitlines()]

def sha(path):
    h = hashlib.sha256()
    with open(path, "rb") as stream:
        for block in iter(lambda: stream.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()

def merged_rows(rows, mids):
    for row, mid in zip(rows, mids):
        assert row["Path"] == mid["Path"]
        assert row["Outcomes"] == mid["Outcomes"]
        row["Metrics"].update(mid["Metrics"])
    return rows

def seed(row):
    return int(re.search(r"-(\d+)\.gob", row["Path"]).group(1))

def merge_bins(metrics, field):
    sums = defaultdict(Counter)
    for metric in metrics:
        for key, row in metric[field].items():
            sums[key].update(row)
    return dict(sums)

def summarize(metrics, detailed=True):
    n = sum(m["Races"] for m in metrics)
    bins = merge_bins(metrics, "Bins")
    field = bins["all"]
    fav = bins["popularity/1"]
    challenge = bins.get("challenge", {})
    low = bins.get("lower_bound_active", {})
    high = bins.get("upper_bound_active", {})
    challenge_cap = bins.get("challenge_upper_bound_active", {})
    report = {
        "Races": n, "Starts": field["Starts"],
        "Brier": sum(m["Brier"] for m in metrics)/n,
        "LogLoss": sum(m["LogLoss"] for m in metrics)/n,
        "ECE20": sum(abs(v["Forecast"]-v["Wins"]) for k,v in bins.items() if k.startswith("prob/"))/field["Starts"],
        "EvenEntrantROI": field["ActualTenths"]/10/field["Starts"],
        "UniformRaceROI": sum(m["RandomPerRaceROI"] for m in metrics)/n,
        "ModelExpectedEntrant": field["ExpectedTenths"]/10/field["Starts"],
        "ModelExpectedUniformRace": sum(m["ExpectedRandomPerRace"] for m in metrics)/n,
        "FavoriteROI": fav["ActualTenths"]/10/fav["Starts"],
        "FavoriteForecast": fav["Forecast"]/fav["Starts"],
        "FavoriteWins": fav["Wins"], "FavoriteWinRate": fav["Wins"]/fav["Starts"],
        "ChallengeROI": challenge.get("ActualTenths",0)/10/max(1,challenge.get("Starts",0)),
        "ChallengeForecast": challenge.get("Forecast",0)/max(1,challenge.get("Starts",0)),
        "ChallengeWinRate": challenge.get("Wins",0)/max(1,challenge.get("Starts",0)),
        "ChallengeWins": challenge.get("Wins",0), "ChallengeStarts": challenge.get("Starts",0),
        "LowerPrice": field["Lower"], "UpperPrice": field["Upper"],
        "LowerActive": low.get("Starts",0), "UpperActive": high.get("Starts",0),
        "ChallengeCapActive": challenge_cap.get("Starts",0),
    }
    if detailed:
        report["Bins"] = bins
        report["Sensitivity"] = merge_bins(metrics,"Sensitivity")
    return report

def cluster_ci(metrics):
    """Percentile cluster bootstrap from race- and starter-weighted totals per master."""
    vectors=[]
    for mm in metrics:
        bins=mm["Bins"];f=bins["popularity/1"];c=bins["challenge"];a=bins["all"]
        vectors.append((mm["Races"],mm["Brier"],mm["LogLoss"],mm["RandomPerRaceROI"],f["ActualTenths"],f["Wins"],c["ActualTenths"],c["Starts"],c["Wins"],a["ActualTenths"],a["Starts"]))
    rr=random.Random(3100031)
    matrix=[]
    for _ in range(3000):
        z=[sum(x) for x in zip(*(rr.choice(vectors) for _ in vectors))]
        matrix.append((z[1]/z[0],z[2]/z[0],z[3]/z[0],z[4]/10/z[0],z[5]/z[0],z[6]/10/z[7],z[8]/z[7],z[9]/10/z[10]))
    names=("Brier","LogLoss","UniformRaceROI","FavoriteROI","FavoriteWinRate","ChallengeROI","ChallengeWinRate","EvenEntrantROI")
    bounds={}
    for name, column in zip(names,zip(*matrix)):
        s=sorted(column); bounds[name]=[s[74],s[2924]]
    return bounds

def calibration(rows):
    names=list(rows[0]["Metrics"])
    summaries={}
    for name in names:
        metrics=[r["Metrics"][name] for r in rows]
        obj=summarize(metrics)
        obj["ClusterPercentile95"]=cluster_ci(metrics)
        obj["ByMaster"]={seed(r): summarize([r["Metrics"][name]],False) for r in rows}
        summaries[name]=obj
    return {"Seeds": [seed(r) for r in rows],"Races":sum(r["Outcomes"] for r in rows),
            "ChallengeWins":sum(r["ChallengeWins"] for r in rows),
            "PriceParityFailures":sum(r["PriceParityFailures"] for r in rows),"Models": summaries}

def distribution(values):
    s=sorted(values)
    return {"Min":s[0],"P25":s[(len(s)-1)//4],"Median":median(s),
            "P75":s[(len(s)-1)*3//4],"Max":s[-1],"Mean":sum(s)/len(s)}

def account_net(a):
    b=a["Balance"];return b["Available"]+b["Held"]-b["Debt"]

def econ_stats(agents):
    sums={k:sum(a[k] for a in agents) for k in ("Stake","Payout","FixedStake","FixedPayout","Loan","Repayment","Refund","LoanDays","Bets","Refunds","Insufficient","Leaves","Rejoins")}
    sums["Agents"]=len(agents)
    sums["AccountROI"]=sums["Payout"]/sums["Stake"] if sums["Stake"] else None
    sums["FixedROI"]=sums["FixedPayout"]/sums["FixedStake"] if sums["FixedStake"] else None
    for key in ("Granted","Escaped","Total","Maximum"):
        sums["Role"+key]=sum(a["Role"][key] for a in agents)
    sums["RoleDesired"]=sum(a["Role"]["Desired"] for a in agents)
    sums["NetWorthDistribution"]=distribution([account_net(a) for a in agents])
    sums["DebtDistribution"]=distribution([a["Balance"]["Debt"] for a in agents])
    return sums

def strategies(rows):
    return {name:list(group) for name,group in groupby(sorted(rows,key=lambda a:a["Strategy"]),key=lambda a:a["Strategy"])}

def economy(cohorts):
    output={"MasterRuns":{},"Pooled":{}}
    all_agents=defaultdict(list)
    all_trajectory=defaultdict(Counter)
    for run in cohorts:
        seed=run["Seed"]
        row={k:v for k,v in run.items() if k not in ("Reports","Supplement")}
        row["Models"]={}
        for variant in ("Reports","Supplement"):
            for name, report in run[variant].items():
                model=row["Models"].setdefault(name,{"Strategies":{},"Ledgers":{}})
                model["Ledgers"][variant]={k:report[k] for k in ("CancelledRaces","LedgerEntries","LedgerMismatch")}
                assert report["LedgerMismatch"]==0
                for strat,participants in strategies(report["Agents"]).items():
                    assert all(min(a["Balance"].values())>=0 and a["Balance"]["Held"]==0 for a in participants)
                    model["Strategies"][strat]=econ_stats(participants)
                    all_agents[(name,strat)].extend(participants)
                for w in report["Weeks"]:
                    if w["Week"]%13==0 or w["Week"]==520:
                        all_trajectory[(name,w["Strategy"],w["Week"])].update({k:v for k,v in w.items() if k not in ("Week","Strategy")})
        output["MasterRuns"][seed]=row
    for (name,strat), agents in all_agents.items():
        out=output["Pooled"].setdefault(name,{})
        out[strat]=econ_stats(agents)
        out[strat]["Trajectory13Weeks"]={week:vals for (model,which,week),vals in sorted(all_trajectory.items()) if model==name and which==strat}
    return output

models=load(RESULTS/"models.json")
freeze=load(RESULTS/"frozen.json")
assert freeze["model_sha256"]==sha(RESULTS/"models.json")
selection=calibration(merged_rows(records("selection.jsonl"),records("mid-short.jsonl")))
development=calibration(merged_rows(records("development.jsonl"),records("mid-development.jsonl")))
holdout=calibration(records("holdout.jsonl"))
assert selection["Races"]==7*104*14 and development["Races"]==109200
assert not set(holdout["Seeds"]).intersection(development["Seeds"])
assert holdout["Races"]>=8*104*14
assert sum(x["PriceParityFailures"] for x in (selection,development,holdout))==0
baseline=load("src/docs/racing/validation/p03-results.json")
b0=development["Models"]["A0"]
ref=baseline["odds"]
assert b0["Races"]==ref["Races"] and b0["Starts"]==ref["Starts"]
assert abs(b0["LogLoss"]-ref["RaceLogLossSum"]/ref["Races"])<1e-10
assert abs(b0["Brier"]-ref["RaceBrierSum"]/ref["Races"])<1e-10
for dim, key, here in (("all","all","all"),("popularity","1","popularity/1"),("challenge","yes","challenge")):
    item=ref["Bins"][dim][key]
    assert b0["Bins"][here]["ActualTenths"]==item["Payout"]
pilot=load(RESULTS/"mc-pilot.json")
mc=load(RESULTS/"mc-final.json")
for r in (pilot,mc):
    r["Summary"]={name:summarize([v],False) for name,v in r["Metrics"].items()}
work=sorted((*Path("src/usecase").glob("p031_*.go"),Path("src/usecase/racing_p3_economy.go"),*Path("src/cmd").glob("p031*/main.go"),Path("summarize.py"),Path("reproduce.sh"),Path("plot_calibration.py")))
source_manifest={str(p):sha(p) for p in work}
cache_records={}
for p in sorted(CACHE.glob("*.meta")):
    cache_records[p.stem]={"Meta":load(p),"SHA256":sha(p.with_suffix(".gob"))}
out={
    "Baseline":{"Head":freeze["head"],"BaseDevelop":baseline["method"]["baseline_sha"],"PR":44,
                "PRStatusAtStart":"open draft, exact requested head","P3AggregateSHA256":sha("src/docs/racing/validation/p03-results.json"),
                "PreviouslyVerifiedP3Hashes":baseline["method"]},
    "Method":{"Freeze":freeze,"Version":{"Master":2,"Schedule":3,"Condition":1,"Engine":1,"Config":2,"ControlOdds":1},
              "Environment":"Go 1.27.4 darwin/arm64 on Darwin 27.2.0, four MC workers; Python 3.9",
              "SourceSHA256":source_manifest,"Binaries":{x:sha(x) for x in ("gen","eval","mc","econ")},
              "CacheFormat":"Go gob, P031Race (engine input with production seed blanked, winner, reported styles); Synthetic only.",
              "Caches":cache_records,"TrainingFeatures":models["Features"],"FittedModels":models["Models"],
              "Market":{"PayoutFactor":0.9,"LowerTenths":11,"UpperTenths":1000,"PopularityTieBreak":"ascending horse ID after price floor"},
              "Bootstraps":{"Replicates":3000,"Seed":3100031,"Unit":"master","Kind":"percentile"},
              "TimeSeconds":{"FitFirst8":8.39,"SelectSeven104":1.285,"DevelopmentFirst15Models":11.226,
                             "MonteCarloPilotWall":3.784,"MonteCarloPilotUserCPU":11.47,"MonteCarloPilotSystemCPU":1.77,
                             "MonteCarloFinalWall":25.625,"MonteCarloFinalUserCPU":93.65,"MonteCarloFinalSystemCPU":14.25}},
    "Selection":selection,"Development":development,"Holdout":holdout,
    "MonteCarloPilot":{k:v for k,v in pilot.items() if k!="Metrics"},"MonteCarlo":mc,
    "Economy":economy([load(RESULTS/f"econ-{v}.json") for v in freeze["economy_seeds"]])
}
with (DOCS/"p031-results.json").open("w") as stream:
    json.dump(out,stream,ensure_ascii=False,separators=(",",":"),allow_nan=False)
    stream.write("\n")
