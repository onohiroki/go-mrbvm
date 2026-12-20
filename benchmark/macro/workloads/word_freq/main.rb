WORDS = [
  "macro", "script", "config", "value", "record", "table", "entry", "field",
  "query", "input", "output", "render", "template", "check", "parse", "result",
  "report", "batch", "update", "delete", "insert", "select", "source", "target",
  "format", "number", "string", "array", "object", "method", "module", "worker",
]
TOKENS = 4000
SEED0 = 67890

def make_text(n)
  parts = []
  seed = SEED0
  i = 0
  while i < n
    seed = (seed * 1103515245 + 12345) % 2147483648
    parts << WORDS[seed % WORDS.length]
    i = i + 1
  end
  parts.join(" ")
end

def frequency(text)
  counts = {}
  words = text.split(" ")
  i = 0
  while i < words.length
    word = words[i]
    if counts.key?(word)
      counts[word] = counts[word] + 1
    else
      counts[word] = 1
    end
    i = i + 1
  end

  keys = counts.keys
  keys.sort!
  checksum = 0
  top_word = ""
  top_count = -1
  i = 0
  while i < keys.length
    key = keys[i]
    count = counts[key]
    checksum = (checksum * 131 + count * 17 + key.length) % 1000000007
    if count > top_count
      top_count = count
      top_word = key
    end
    i = i + 1
  end
  "tokens=" + words.length.to_s +
    " unique=" + keys.length.to_s +
    " top=" + top_word + ":" + top_count.to_s +
    " checksum=" + checksum.to_s
end

puts frequency(make_text(TOKENS))
