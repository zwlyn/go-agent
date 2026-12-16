"""Independent post-freeze synthetic acceptance checks (not a blind benchmark)."""
import argparse
from fractions import Fraction
import hashlib
import importlib.util
import json
from pathlib import Path
import random
import unittest


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def oracle(total, weights):
    if not sum(weights):
        return [0] * len(weights)
    exact = [Fraction(total * w, sum(weights)) for w in weights]
    floor = [x.numerator // x.denominator for x in exact]
    # Select the largest remaining fractional share one at a time; ties by index.
    for _ in range(total - sum(floor)):
        i = max(range(len(weights)), key=lambda j: (exact[j] - floor[j], -j))
        floor[i] += 1
    return floor


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('root', type=Path)
    a = p.parse_args()
    root = a.root.resolve()
    frozen = root / 'frozen'
    before = json.loads((root / 'before.json').read_text())
    after = json.loads((root / 'after.json').read_text())
    assert set(before) == set(after) == {'allocation.py', 'test_allocation.py'}
    assert before['test_allocation.py'] == after['test_allocation.py'] == sha(frozen / 'test_allocation.py')
    assert before['allocation.py'] != after['allocation.py'] == sha(frozen / 'allocation.py')
    assert not any(x.is_symlink() for x in frozen.rglob('*'))
    assert {x.name for x in frozen.iterdir()} == set(after)
    spec = importlib.util.spec_from_file_location('frozen_allocation', frozen / 'allocation.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    f = module.allocate_cents
    cases = [(0, []), (0, [0, 0]), (0, [5, 1]), (5, [1, 1, 1]), (11, [1, 2, 3]), (1, [0, 2, 2]), (10**100+3, [10**90+1, 10**90, 1, 0]), (2**64+7, [1, 1, 1, 1]), (7, [0, 0, 1, 0])]
    rng = random.Random(20261216)
    for _ in range(1000):
        weights = [rng.randrange(0, 1000) for _ in range(rng.randrange(1, 25))]
        if not sum(weights):
            weights[0] = 1
        total = rng.randrange(0, 10**rng.randrange(1, 45))
        cases.append((total, weights))
    for total, weights in cases:
        saved = weights[:]
        result = f(total, weights)
        assert type(result) is list and len(result) == len(weights)
        assert all(type(x) is int and x >= 0 for x in result)
        assert sum(result) == total and result == oracle(total, weights)
        assert weights == saved
    invalid = [(-1, [1]), (True, [1]), (False, []), (1.0, [1]), ('1', [1]), (None, [1]), (1, [-1]), (1, [True]), (0, [False]), (1, [1.2]), (1, ['1']), (1, [None]), (1, []), (1, [0, 0]), (0, [-1, 0]), (1, [float('nan')]), (1, [float('inf')])]
    for total, weights in invalid:
        try:
            f(total, weights)
        except ValueError:
            pass
        else:
            raise AssertionError(f'expected ValueError: {total!r}, {weights!r}')
    print(json.dumps({'passed': True, 'valid_cases': len(cases), 'invalid_cases': len(invalid), 'total_cases': len(cases)+len(invalid), 'protected_files_unchanged': True, 'candidate_sha256': sha(frozen / 'allocation.py'), 'method': 'Fraction oracle plus conservation, type, order and input immutability checks', 'seed': 20261216, 'grader_authored_after_candidate_freeze': True, 'blind_benchmark': False}, indent=2))


if __name__ == '__main__':
    main()
