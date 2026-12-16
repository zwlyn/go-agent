def allocate_cents(total, weights):
    """Allocate a nonnegative integer total across weighted recipients."""
    if not isinstance(total, int) or isinstance(total, bool) or total < 0:
        raise ValueError("total must be a nonnegative integer")
    weights = list(weights)
    if any(not isinstance(w, int) or isinstance(w, bool) or w < 0 for w in weights):
        raise ValueError("weights must be nonnegative integers")
    denominator = sum(weights)
    if denominator == 0:
        if total != 0:
            raise ValueError("positive total requires positive weight")
        return [0] * len(weights)

    shares = [divmod(total * w, denominator) for w in weights]
    amounts = [q for q, _ in shares]
    remaining = total - sum(amounts)
    order = sorted(range(len(weights)), key=lambda i: (-shares[i][1], i))
    for i in order[:remaining]:
        amounts[i] += 1
    return amounts
