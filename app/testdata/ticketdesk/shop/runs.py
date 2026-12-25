def unpack(text):
    out = ""
    for i in range(0, len(text), 2):
        out += int(text[i]) * text[i + 1]
    return out
