import argparse
import collections
import hashlib
import json
import subprocess

parser = argparse.ArgumentParser()
parser.add_argument('--odds', required=True)
parser.add_argument('--economy', required=True)
parser.add_argument('--binary', required=True)
parser.add_argument('--output', required=True)
parser.add_argument('--baseline', required=True)
args = parser.parse_args()

with open(args.odds) as stream:
    runs = [json.loads(line) for line in stream]
assert len(runs) == 15
assert sum(run['Races'] for run in runs) >= 100000
with open(args.economy) as stream:
    economic = json.load(stream)['Economy']
assert len(economic['Agents']) == 100
assert len(economic['Weeks']) == 520 * 7

def combine(items):
    result = collections.Counter()
    for item in items:
        result.update(item)
    return dict(result)

bins = {}
for dimension in runs[0]['Bins']:
    keys = sorted({key for run in runs for key in run['Bins'][dimension]})
    bins[dimension] = {key: combine(run['Bins'][dimension][key] for run in runs if key in run['Bins'][dimension]) for key in keys}
candidates = {}
for name in runs[0]['Candidates']:
    samples = [run['Candidates'][name] for run in runs]
    candidates[name] = {
        'Races': sum(sample['Races'] for sample in samples),
        'BrierSum': sum(sample['BrierSum'] for sample in samples),
        'LogLossSum': sum(sample['LogLossSum'] for sample in samples),
        'Bins': {key: combine(sample['Bins'][key] for sample in samples if key in sample['Bins'])
                 for key in samples[0]['Bins']},
    }
paths = ['domain/racing/odds.go','domain/fgb/finance.go','usecase/racing_v9_simulation.go',
         'usecase/racing_p3_simulation.go','usecase/racing_p3_economy.go','cmd/racing-p3-sim/main.go',
         'cmd/racing-p3-sim/aggregate.py']
hashes = {path: hashlib.sha256(open(path,'rb').read()).hexdigest() for path in paths}
with open(args.odds,'rb') as f: output_hash=hashlib.sha256(f.read()).hexdigest()
with open(args.economy,'rb') as f: economy_hash=hashlib.sha256(f.read()).hexdigest()
report = {
  'method': {
    'baseline_sha': args.baseline,
    'source_sha256': hashes,
    'binary_sha256': hashlib.sha256(open(args.binary,'rb').read()).hexdigest(),
    'odds_output_jsonl_sha256': output_hash,
    'economy_output_jsonl_sha256': economy_hash,
    'commands': ['go build -buildvcs=false -trimpath -o tmp/racing/p03/p3-sim ./cmd/racing-p3-sim', 'tmp/racing/p03/p3-sim -seed 25001 -masters 15 -weeks 520 -workers 4', 'tmp/racing/p03/p3-sim -seed 25001 -masters 1 -weeks 520 -workers 1 -economy'],
    'go_version': subprocess.check_output(['go','version'],text=True).strip(),
    'master_seeds': [r['Seed'] for r in runs],
    'weeks_per_master': 520,
    'repeated_same_schedule': False,
    'economy_master_seed': runs[0]['Seed'],
    'economy_agent_count': 100,
    'economy_weeks': 520,
  },
  'odds': {
    'Races': sum(r['Races'] for r in runs),
    'Starts': sum(r['Starts'] for r in runs),
    'LowerLimit': sum(r['LowerLimit'] for r in runs),
    'UpperLimit': sum(r['UpperLimit'] for r in runs),
    'RaceBrierSum': sum(r['RaceBrierSum'] for r in runs),
    'RaceLogLossSum': sum(r['RaceLogLossSum'] for r in runs),
    'Bins': bins,
    'Candidates': candidates,
    'ByMaster': [{k:v for k,v in r.items() if k not in ['Economy']} for r in runs]
  },
  'economy': economic,
}
with open(args.output,'w') as f:
    json.dump(report,f,ensure_ascii=False,separators=(',', ':'))
    f.write('\n')
print('races',report['odds']['Races'],'starts',report['odds']['Starts'],'ledger',report['economy']['LedgerEntries'])
for name,c in candidates.items():
    print(name,'brier',c['BrierSum']/c['Races'],'log',c['LogLossSum']/c['Races'])
    for key in ('all','popularity_1','challenge'):
      b=c['Bins'][key];print(key, 'n', b['Starts'],'pred', b['ProbabilitySum']/b['Starts'], 'actual',b['Wins']/b['Starts'],'expected ROI',b['ExpectedPayout']/b['Stake'],'actual ROI',b['Payout']/b['Stake'])
