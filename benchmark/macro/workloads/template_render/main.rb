ROWS = 65
ROUNDS = 1
SEED0 = 13579
NAMES = [
  "alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel",
  "india", "juliet", "kilo", "lima", "mike", "november", "oscar", "papa",
]

TEMPLATE =
  "Report: ${title}\n" +
  "FOR row IN rows\n" +
  "${row.name}: ${row.value} + ${row.tax}\n" +
  "END\n" +
  "Total: ${total}"

def make_rows(n)
  rows = []
  seed = SEED0
  i = 0
  while i < n
    seed = (seed * 1103515245 + 12345) % 2147483648
    name = NAMES[seed % NAMES.length] + "-" + i.to_s
    seed = (seed * 1103515245 + 12345) % 2147483648
    value = (seed % 5000) + 10
    seed = (seed * 1103515245 + 12345) % 2147483648
    tax = (value * ((seed % 15) + 5)) / 100
    row = {}
    row["name"] = name
    row["value"] = value
    row["tax"] = tax
    rows << row
    i = i + 1
  end
  rows
end

class Renderer
  def initialize(environment)
    @env = environment
  end

  def lookup(name, local)
    parts = name.split(".")
    first = parts[0]
    if !local.nil? && local.key?(first)
      value = local[first]
    elsif @env.key?(first)
      value = @env[first]
    else
      raise "missing template variable: " + name
    end
    index = 1
    while index < parts.length
      value = value[parts[index]]
      index = index + 1
    end
    value.to_s
  end

  def interpolate(text, local)
    result = ""
    while text.include?("${")
      start = text.index("${")
      result = result + text[0, start]
      text = text[(start + 2), text.length - start - 2]
      finish = text.index("}")
      name = text[0, finish]
      text = text[(finish + 1), text.length - finish - 1]
      result = result + lookup(name, local)
    end
    result + text
  end

  def render(template, rows)
    lines = template.split("\n")
    output = []
    i = 0
    while i < lines.length
      line = lines[i]
      if line.start_with?("FOR ")
        parts = line.split(" ")
        var = parts[1]
        stop = i + 1
        while lines[stop] != "END"
          stop = stop + 1
        end
        rows.each do |row|
          local = {}
          local[var] = row
          j = i + 1
          while j < stop
            output << interpolate(lines[j], local)
            j = j + 1
          end
        end
        i = stop + 1
      else
        output << interpolate(line, nil)
        i = i + 1
      end
    end
    output.join("\n")
  end
end

rows = make_rows(ROWS)
total = 0
rows.each do |row|
  total = total + row["value"] + row["tax"]
end
renderer = Renderer.new({"title" => "Quarterly macro report", "total" => total})
rendered = ""
r = 0
while r < ROUNDS
  rendered = renderer.render(TEMPLATE, rows)
  r = r + 1
end
out_lines = rendered.split("\n")
puts "rounds=" + ROUNDS.to_s +
  " bytes=" + rendered.length.to_s +
  " lines=" + out_lines.length.to_s +
  " first=" + out_lines[0] +
  " last=" + out_lines[out_lines.length - 1]
