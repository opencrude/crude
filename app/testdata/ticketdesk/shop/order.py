def plan(needs):
    out = []

    def visit(name):
        for need in needs[name]:
            visit(need)
        out.append(name)

    for name in needs:
        visit(name)
    return out
