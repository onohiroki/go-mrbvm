ROWS = 65
ROUNDS = 1
SEED0 = 13579
NAMES = [
    "alpha",
    "bravo",
    "charlie",
    "delta",
    "echo",
    "foxtrot",
    "golf",
    "hotel",
    "india",
    "juliet",
    "kilo",
    "lima",
    "mike",
    "november",
    "oscar",
    "papa",
]

TEMPLATE = (
    "Report: ${title}\n"
    "FOR row IN rows\n"
    "${row.name}: ${row.value} + ${row.tax}\n"
    "END\n"
    "Total: ${total}"
)


def make_rows(n):
    rows = []
    seed = SEED0
    i = 0
    while i < n:
        seed = (seed * 1103515245 + 12345) % 2147483648
        name = NAMES[seed % len(NAMES)] + "-" + str(i)
        seed = (seed * 1103515245 + 12345) % 2147483648
        value = (seed % 5000) + 10
        seed = (seed * 1103515245 + 12345) % 2147483648
        tax = (value * ((seed % 15) + 5)) // 100
        row = {}
        row["name"] = name
        row["value"] = value
        row["tax"] = tax
        rows.append(row)
        i = i + 1
    return rows


class Renderer:
    def __init__(self, environment):
        self.env = environment

    def lookup(self, name, local):
        parts = name.split(".")
        first = parts[0]
        if local is not None and first in local:
            value = local[first]
        elif first in self.env:
            value = self.env[first]
        else:
            raise ValueError("missing template variable: " + name)
        index = 1
        while index < len(parts):
            value = value[parts[index]]
            index = index + 1
        return str(value)

    def interpolate(self, text, local):
        result = ""
        while "${" in text:
            start = text.index("${")
            result = result + text[:start]
            text = text[start + 2 :]
            end = text.index("}")
            name = text[:end]
            text = text[end + 1 :]
            result = result + self.lookup(name, local)
        return result + text

    def render(self, template, rows):
        lines = template.split("\n")
        output = []
        i = 0
        while i < len(lines):
            line = lines[i]
            if line.startswith("FOR "):
                parts = line.split(" ")
                var = parts[1]
                stop = i + 1
                while lines[stop] != "END":
                    stop = stop + 1
                for row in rows:
                    local = {}
                    local[var] = row
                    j = i + 1
                    while j < stop:
                        output.append(self.interpolate(lines[j], local))
                        j = j + 1
                i = stop + 1
            else:
                output.append(self.interpolate(line, None))
                i = i + 1
        return "\n".join(output)


rows = make_rows(ROWS)
total = 0
for row in rows:
    total = total + row["value"] + row["tax"]
renderer = Renderer({"title": "Quarterly macro report", "total": total})
rendered = ""
r = 0
while r < ROUNDS:
    rendered = renderer.render(TEMPLATE, rows)
    r = r + 1
out_lines = rendered.split("\n")
print(
    "rounds="
    + str(ROUNDS)
    + " bytes="
    + str(len(rendered))
    + " lines="
    + str(len(out_lines))
    + " first="
    + out_lines[0]
    + " last="
    + out_lines[len(out_lines) - 1]
)
