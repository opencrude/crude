def lines(text, width):
    out = [""]
    for word in text.split():
        if len(out[-1]) + len(word) < width:
            out[-1] = (out[-1] + " " + word).strip()
        else:
            out.append(word)
    return out
