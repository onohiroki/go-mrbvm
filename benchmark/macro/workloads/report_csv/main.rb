REGIONS = ["north", "south", "east", "west", "central"]
PRODUCTS = ["widget", "gadget", "sprocket", "bolt", "nut", "washer", "gear"]
ROWS = 1500
SEED0 = 12345

def make_lines(n)
  lines = []
  seed = SEED0
  i = 0
  while i < n
    seed = (seed * 1103515245 + 12345) % 2147483648
    region = REGIONS[seed % 5]
    seed = (seed * 1103515245 + 12345) % 2147483648
    product = PRODUCTS[seed % 7]
    seed = (seed * 1103515245 + 12345) % 2147483648
    qty = (seed % 25) + 1
    seed = (seed * 1103515245 + 12345) % 2147483648
    price = (seed % 900) + 100
    lines << region + "," + product + "," + qty.to_s + "," + price.to_s
    i = i + 1
  end
  lines
end

def summarize(lines)
  totals = {}
  counts = {}
  best = {}
  lines.each do |line|
    parts = line.split(",")
    key = parts[0] + "|" + parts[1]
    qty = parts[2].to_i
    price = parts[3].to_i
    amount = qty * price
    if totals.key?(key)
      totals[key] = totals[key] + amount
      counts[key] = counts[key] + 1
      if amount > best[key]
        best[key] = amount
      end
    else
      totals[key] = amount
      counts[key] = 1
      best[key] = amount
    end
  end

  keys = totals.keys
  keys.sort!
  checksum = 0
  grand = 0
  top_key = ""
  top_total = -1
  i = 0
  while i < keys.length
    key = keys[i]
    total = totals[key]
    count = counts[key]
    peak = best[key]
    grand = grand + total
    checksum = (checksum * 31 + total + count * 7 + peak) % 1000000007
    if total > top_total
      top_total = total
      top_key = key
    end
    i = i + 1
  end
  "rows=" + lines.length.to_s +
    " keys=" + keys.length.to_s +
    " total=" + grand.to_s +
    " top=" + top_key + ":" + top_total.to_s +
    " checksum=" + checksum.to_s
end

puts summarize(make_lines(ROWS))
