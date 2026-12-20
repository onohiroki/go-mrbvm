NODES = 400
SEED0 = 424242

def make_graph(n)
  names = []
  i = 0
  while i < n
    names << "t" + i.to_s
    i = i + 1
  end

  deps = {}
  weights = {}
  seed = SEED0
  i = 0
  while i < n
    name = names[i]
    dlist = []
    if i > 0
      dlist << names[i - 1]
      seed = (seed * 1103515245 + 12345) % 2147483648
      if i % 3 == 0
        d = names[seed % i]
        if !dlist.include?(d)
          dlist << d
        end
      end
      if i % 7 == 0
        seed = (seed * 1103515245 + 12345) % 2147483648
        d = names[seed % i]
        if !dlist.include?(d)
          dlist << d
        end
      end
    end
    deps[name] = dlist
    seed = (seed * 1103515245 + 12345) % 2147483648
    weights[name] = (seed % 97) + 1
    i = i + 1
  end
  [names, deps, weights]
end

def evaluate(names, deps, weights)
  indegree = {}
  dependents = {}
  names.each do |name|
    indegree[name] = 0
    dependents[name] = []
  end
  names.each do |name|
    deps[name].each do |dep|
      indegree[name] = indegree[name] + 1
      dependents[dep] << name
    end
  end

  queue = []
  names.each do |name|
    if indegree[name] == 0
      queue << name
    end
  end

  cumulative = {}
  qi = 0
  ordered = 0
  total = 0
  checksum = 0
  while qi < queue.length
    name = queue[qi]
    qi = qi + 1
    w = weights[name]
    deps[name].each do |dep|
      w = w + cumulative[dep]
    end
    cumulative[name] = w
    total = total + w
    checksum = (checksum * 131 + w + name.length * 17 + ordered * 3) % 1000000007
    ordered = ordered + 1
    dependents[name].each do |nxt|
      indegree[nxt] = indegree[nxt] - 1
      if indegree[nxt] == 0
        queue << nxt
      end
    end
  end

  "nodes=" + names.length.to_s +
    " ordered=" + ordered.to_s +
    " total=" + total.to_s +
    " checksum=" + checksum.to_s
end

graph = make_graph(NODES)
puts evaluate(graph[0], graph[1], graph[2])
