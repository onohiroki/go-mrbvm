WORDS = [
    "macro",
    "script",
    "config",
    "value",
    "record",
    "table",
    "entry",
    "field",
    "query",
    "input",
    "output",
    "render",
    "template",
    "check",
    "parse",
    "result",
    "report",
    "batch",
    "update",
    "delete",
    "insert",
    "select",
    "source",
    "target",
    "format",
    "number",
    "string",
    "array",
    "object",
    "method",
    "module",
    "worker",
]
TOKENS = 4000
SEED0 = 67890


def make_text(n):
    parts = []
    seed = SEED0
    i = 0
    while i < n:
        seed = (seed * 1103515245 + 12345) % 2147483648
        parts.append(WORDS[seed % len(WORDS)])
        i = i + 1
    return " ".join(parts)


def frequency(text):
    counts = {}
    words = text.split(" ")
    i = 0
    while i < len(words):
        word = words[i]
        if word in counts:
            counts[word] = counts[word] + 1
        else:
            counts[word] = 1
        i = i + 1

    keys = list(counts.keys())
    keys.sort()
    checksum = 0
    top_word = ""
    top_count = -1
    i = 0
    while i < len(keys):
        key = keys[i]
        count = counts[key]
        checksum = (checksum * 131 + count * 17 + len(key)) % 1000000007
        if count > top_count:
            top_count = count
            top_word = key
        i = i + 1
    return (
        "tokens="
        + str(len(words))
        + " unique="
        + str(len(keys))
        + " top="
        + top_word
        + ":"
        + str(top_count)
        + " checksum="
        + str(checksum)
    )


print(frequency(make_text(TOKENS)))
