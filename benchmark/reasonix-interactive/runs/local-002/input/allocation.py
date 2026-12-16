def allocate_cents(total, weights):
    """Allocate a nonnegative integer total across weighted recipients."""
    return [round(total * weight / sum(weights)) for weight in weights]
