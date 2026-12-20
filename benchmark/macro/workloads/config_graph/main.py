NODES = 400
SEED0 = 424242


def make_graph(n):
    names = []
    i = 0
    while i < n:
        names.append("t" + str(i))
        i = i + 1

    deps = {}
    weights = {}
    seed = SEED0
    i = 0
    while i < n:
        name = names[i]
        dlist = []
        if i > 0:
            dlist.append(names[i - 1])
            seed = (seed * 1103515245 + 12345) % 2147483648
            if i % 3 == 0:
                d = names[seed % i]
                if d not in dlist:
                    dlist.append(d)
            if i % 7 == 0:
                seed = (seed * 1103515245 + 12345) % 2147483648
                d = names[seed % i]
                if d not in dlist:
                    dlist.append(d)
        deps[name] = dlist
        seed = (seed * 1103515245 + 12345) % 2147483648
        weights[name] = (seed % 97) + 1
        i = i + 1
    return (names, deps, weights)


def evaluate(names, deps, weights):
    indegree = {}
    dependents = {}
    for name in names:
        indegree[name] = 0
        dependents[name] = []
    for name in names:
        for dep in deps[name]:
            indegree[name] = indegree[name] + 1
            dependents[dep].append(name)

    queue = []
    for name in names:
        if indegree[name] == 0:
            queue.append(name)

    cumulative = {}
    qi = 0
    ordered = 0
    total = 0
    checksum = 0
    while qi < len(queue):
        name = queue[qi]
        qi = qi + 1
        w = weights[name]
        for dep in deps[name]:
            w = w + cumulative[dep]
        cumulative[name] = w
        total = total + w
        checksum = (checksum * 131 + w + len(name) * 17 + ordered * 3) % 1000000007
        ordered = ordered + 1
        for nxt in dependents[name]:
            indegree[nxt] = indegree[nxt] - 1
            if indegree[nxt] == 0:
                queue.append(nxt)

    return (
        "nodes="
        + str(len(names))
        + " ordered="
        + str(ordered)
        + " total="
        + str(total)
        + " checksum="
        + str(checksum)
    )


graph = make_graph(NODES)
print(evaluate(graph[0], graph[1], graph[2]))
