def replay(size, keys):
    kept = []
    for key in keys:
        if key in kept:
            continue
        kept.append(key)
        if len(kept) > size:
            kept.pop(0)
    return kept
