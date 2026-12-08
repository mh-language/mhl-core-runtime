"""The few statistics the report needs, with no dependency beyond the standard library."""
from math import comb, sqrt
import random


def quantile(values, q):
    """Linear-interpolated quantile (the same rule as numpy's default)."""
    xs = sorted(values)
    if not xs:
        return None
    position = (len(xs) - 1) * q
    low = int(position)
    high = min(low + 1, len(xs) - 1)
    return xs[low] + (xs[high] - xs[low]) * (position - low)


def median(values):
    return quantile(values, 0.5)


def mean(values):
    values = list(values)
    return sum(values) / len(values) if values else None


def summary(values):
    values = [v for v in values if v is not None]
    if not values:
        return None
    return {"n": len(values), "median": median(values), "p25": quantile(values, 0.25),
            "p75": quantile(values, 0.75), "p95": quantile(values, 0.95),
            "min": min(values), "max": max(values), "mean": mean(values)}


def bootstrap(statistic, samples, iterations=2000, seed=7, level=0.95):
    """Percentile bootstrap CI of statistic(*samples), each sample resampled on its own."""
    rng = random.Random(seed)
    estimates = []
    for _ in range(iterations):
        drawn = [[rng.choice(s) for _ in s] for s in samples]
        value = statistic(*drawn)
        if value is not None:
            estimates.append(value)
    tail = (1 - level) / 2
    return quantile(estimates, tail), quantile(estimates, 1 - tail)


def median_ratio(a, b):
    """median(a) / median(b) with a 95% bootstrap CI: (ratio, low, high)."""
    if not a or not b or median(b) == 0:
        return None
    ratio = lambda x, y: median(x) / median(y) if median(y) else None  # noqa: E731
    low, high = bootstrap(ratio, [a, b])
    return ratio(a, b), low, high


def linear_fit(points):
    """Least squares y = intercept + slope·x over (x, y) points: (intercept, slope)."""
    n = len(points)
    mx = sum(x for x, _ in points) / n
    my = sum(y for _, y in points) / n
    sxx = sum((x - mx) ** 2 for x, _ in points)
    if sxx == 0:
        return None
    slope = sum((x - mx) * (y - my) for x, y in points) / sxx
    return my - slope * mx, slope


def linear_fit_ci(points, iterations=2000, seed=7):
    """Fit plus 95% bootstrap CIs (resampling points): {intercept, slope, *_low, *_high}."""
    fit = linear_fit(points)
    if fit is None:
        return None
    rng = random.Random(seed)
    intercepts, slopes = [], []
    for _ in range(iterations):
        drawn = linear_fit([rng.choice(points) for _ in points])
        if drawn:
            intercepts.append(drawn[0])
            slopes.append(drawn[1])
    return {"intercept": fit[0], "slope": fit[1],
            "intercept_low": quantile(intercepts, 0.025), "intercept_high": quantile(intercepts, 0.975),
            "slope_low": quantile(slopes, 0.025), "slope_high": quantile(slopes, 0.975)}


def wilson(successes, n, z=1.96):
    """Wilson score interval of a proportion: (p, low, high)."""
    if n == 0:
        return None
    p = successes / n
    centre = (p + z * z / (2 * n)) / (1 + z * z / n)
    half = z * sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / (1 + z * z / n)
    return p, max(0.0, centre - half), min(1.0, centre + half)


def mcnemar_exact(only_a, only_b):
    """Two-sided exact McNemar p-value from the discordant pair counts."""
    n = only_a + only_b
    if n == 0:
        return 1.0
    k = min(only_a, only_b)
    tail = sum(comb(n, i) for i in range(k + 1)) / 2 ** n
    return min(1.0, 2 * tail)


def paired_difference(pairs, iterations=4000, seed=7, level=0.90):
    """Paired difference of two proportions over the same cases, with a percentile bootstrap CI
    that resamples whole cases (both answers move together): (diff, low, high).

    pairs: [(a_correct, b_correct)] booleans. A 90% interval is the TOST view at 5%: the two
    are equivalent within ±δ when the whole interval lies inside (-δ, δ).
    """
    pairs = list(pairs)
    if not pairs:
        return None
    diff = lambda drawn: sum(a - b for a, b in drawn) / len(drawn)  # noqa: E731
    rng = random.Random(seed)
    estimates = sorted(diff([rng.choice(pairs) for _ in pairs]) for _ in range(iterations))
    tail = (1 - level) / 2
    return diff(pairs), quantile(estimates, tail), quantile(estimates, 1 - tail)


def equivalent(interval, margin):
    """TOST decision for a (diff, low, high) interval and a margin δ (same units)."""
    if interval is None:
        return None
    _, low, high = interval
    return -margin < low and high < margin


def cohen_kappa(a_labels, b_labels):
    """Cohen's κ between two raters' labels over the same items: (agreement, kappa)."""
    pairs = list(zip(a_labels, b_labels))
    if not pairs:
        return None
    n = len(pairs)
    observed = sum(a == b for a, b in pairs) / n
    count_a, count_b = {}, {}
    for a, b in pairs:
        count_a[a] = count_a.get(a, 0) + 1
        count_b[b] = count_b.get(b, 0) + 1
    expected = sum(count_a[label] * count_b.get(label, 0) for label in count_a) / (n * n)
    kappa = 1.0 if expected == 1 else (observed - expected) / (1 - expected)
    return observed, kappa


def union_length(intervals):
    """Total length covered by a set of [start, end] intervals."""
    total, current_start, current_end = 0.0, None, None
    for start, end in sorted(intervals):
        if current_end is None or start > current_end:
            if current_end is not None:
                total += current_end - current_start
            current_start, current_end = start, end
        else:
            current_end = max(current_end, end)
    if current_end is not None:
        total += current_end - current_start
    return total
