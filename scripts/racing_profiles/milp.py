"""#106: 静的な出走枠の存在確認のみ。Goの実番組とは独立。"""
from collections import Counter
from itertools import combinations
import json

import numpy as np
from scipy.optimize import Bounds, LinearConstraint, milp
from scipy.sparse import lil_matrix


def main():
    slots = [day * 1440 + minute for day in range(7)
             for minute in ((750, 1260) if day < 4 else (750, 1080, 1260))]
    n = len(slots)
    variables = 41 * n  # 40頭×17枠 + DIV.1を示す17変数
    rows = []

    def cap(coefficients, low, high):
        rows.append((coefficients, low, high))

    cap({40*n+t: 1 for t in range(n)}, 6, 6)
    for t in range(n):
        cap({**{h*n+t: 1 for h in range(16)}, 40*n+t: -6}, 0, 0)
        cap({**{h*n+t: 1 for h in range(16, 40)}, 40*n+t: 4}, 6, 6)
    for h in range(40):
        lo = 2 if h < 16 else 3
        cap({h*n+t: 1 for t in range(n)}, lo, lo+1)
        for a, b in combinations(range(n), 2):
            gap = slots[b] - slots[a]
            # 同一JST日と168時間周期の折り返しを別々に確認。
            if slots[a]//1440 == slots[b]//1440 or min(gap, 10080-gap) < 1380:
                cap({h*n+a: 1, h*n+b: 1}, 0, 1)
    matrix = lil_matrix((len(rows), variables))
    for i, (coefficients, _, _) in enumerate(rows):
        for j, value in coefficients.items():
            matrix[i, j] = value
    limits = LinearConstraint(matrix.tocsr(), [r[1] for r in rows], [r[2] for r in rows])
    # Issueにある実行可能例を優先するだけ。各枠のDIVは自由変数で、実番組には流用しない。
    objective = np.zeros(variables)
    for t in (4, 8, 9, 14, 16, 17):
        objective[40*n+t-1] = -1
    result = milp(objective, integrality=1, bounds=Bounds(0, 1), constraints=limits)
    if not result.success or np.max(np.abs(result.x-np.rint(result.x))) > 1e-6:
        raise RuntimeError(result.message)
    assignment = np.rint(result.x).astype(int).reshape(41, n)
    x, div = assignment[:40], assignment[40]
    if (not np.isin(assignment, [0, 1]).all() or div.sum() != 6 or
            (x[:16].sum(axis=0) != 6*div).any() or (x[16:].sum(axis=0) != 6-4*div).any()):
        raise ValueError("invalid field")
    gaps = []
    for i, row in enumerate(x):
        times = [at for at, used in zip(slots, row) if used]
        if len({t//1440 for t in times}) != len(times) or len(times) not in ((2, 3) if i < 16 else (3, 4)):
            raise ValueError("invalid exposure")
        gaps.extend(b-a for a, b in zip(times, times[1:]+[times[0]+10080]))
    if min(gaps) < 1380:
        raise ValueError("invalid interval")
    print(json.dumps({"div1": (np.flatnonzero(div)+1).tolist(), "starts": int(x.sum()),
                      "D1": Counter(x[:16].sum(axis=1).tolist()), "D2": Counter(x[16:].sum(axis=1).tolist()),
                      "minimum_minutes": min(gaps), "violations": 0}))


if __name__ == "__main__":
    main()
