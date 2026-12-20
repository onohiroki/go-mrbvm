REGIONS = ["north", "south", "east", "west", "central"]
PRODUCTS = ["widget", "gadget", "sprocket", "bolt", "nut", "washer", "gear"]
ROWS = 1500
SEED0 = 12345


def make_lines(n):
    lines = []
    seed = SEED0
    i = 0
    while i < n:
        seed = (seed * 1103515245 + 12345) % 2147483648
        region = REGIONS[seed % 5]
        seed = (seed * 1103515245 + 12345) % 2147483648
        product = PRODUCTS[seed % 7]
        seed = (seed * 1103515245 + 12345) % 2147483648
        qty = (seed % 25) + 1
        seed = (seed * 1103515245 + 12345) % 2147483648
        price = (seed % 900) + 100
        lines.append(region + "," + product + "," + str(qty) + "," + str(price))
        i = i + 1
    return lines


def summarize(lines):
    totals = {}
    counts = {}
    best = {}
    for line in lines:
        parts = line.split(",")
        key = parts[0] + "|" + parts[1]
        qty = int(parts[2])
        price = int(parts[3])
        amount = qty * price
        if key in totals:
            totals[key] = totals[key] + amount
            counts[key] = counts[key] + 1
            if amount > best[key]:
                best[key] = amount
        else:
            totals[key] = amount
            counts[key] = 1
            best[key] = amount

    keys = list(totals.keys())
    keys.sort()
    checksum = 0
    grand = 0
    top_key = ""
    top_total = -1
    i = 0
    while i < len(keys):
        key = keys[i]
        total = totals[key]
        count = counts[key]
        peak = best[key]
        grand = grand + total
        checksum = (checksum * 31 + total + count * 7 + peak) % 1000000007
        if total > top_total:
            top_total = total
            top_key = key
        i = i + 1
    return (
        "rows="
        + str(len(lines))
        + " keys="
        + str(len(keys))
        + " total="
        + str(grand)
        + " top="
        + top_key
        + ":"
        + str(top_total)
        + " checksum="
        + str(checksum)
    )


print(summarize(make_lines(ROWS)))
