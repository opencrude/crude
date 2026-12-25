"""The desk of the live continuation test. See app/live_continuation_test.go."""
import datetime, importlib, json, random, sys, os

HERE = os.path.dirname(os.path.abspath(__file__))
STATE = open(os.path.join(HERE, "desk.path")).read().strip()
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True

TICKETS = [
    ("intervals", "merge(items) must also join intervals that touch, such as (1, 2) and (2, 5).",
     [("merge", ([(5, 6), (1, 2), (2, 4)],), [(1, 4), (5, 6)]), ("merge", ([(1, 9), (2, 3)],), [(1, 9)]), ("merge", ([],), [])]),
    ("roman", "parse(text) reads XIV as 16. A smaller sign before a larger one is subtracted.",
     [("parse", ("XIV",), 14), ("parse", ("MCMXCIV",), 1994), ("parse", ("III",), 3)]),
    ("cache", "replay(size, keys) returns the keys that a cache keeps after the reads, oldest first. A read must make a key the newest again.",
     [("replay", (2, ["a", "b", "a", "c"]), ["a", "c"]), ("replay", (3, ["a", "b", "c", "a", "d"]), ["c", "a", "d"]), ("replay", (1, ["a", "b"]), ["b"])]),
    ("csvline", "split(line) breaks quoted fields. A comma inside quotes is text and two quotes inside quotes are one quote.",
     [("split", ('a,"b,c",d',), ["a", "b,c", "d"]), ("split", ('"say ""hi""",2',), ['say "hi"', "2"]), ("split", ("a,,b",), ["a", "", "b"])]),
    ("order", "plan(needs) must return names so that each comes after what it needs; with a choice, in the order of the alphabet. It must raise ValueError for a cycle.",
     [("plan", ({"b": ["a"], "a": [], "c": ["a"]},), ["a", "b", "c"]), ("plan", ({"a": ["z"], "z": [], "m": []},), ["m", "z", "a"]), ("plan", ({"a": ["b"], "b": ["a"]},), ValueError)]),
    ("money", "share(cents, people) loses cents. The parts must add up to the total and the first people get the extra cents.",
     [("share", (100, 3), [34, 33, 33]), ("share", (5, 4), [2, 1, 1, 1]), ("share", (0, 2), [0, 0])]),
    ("runs", "unpack(text) fails for counts of two or more digits: 12a means twelve times a.",
     [("unpack", ("12a1b",), "a" * 12 + "b"), ("unpack", ("3x10y",), "xxx" + "y" * 10), ("unpack", ("",), "")]),
    ("version", "newer(a, b) is wrong for test versions. 1.0.0-rc1 is older than 1.0.0, and 1.10.0 is newer than 1.9.0.",
     [("newer", ("1.0.0", "1.0.0-rc1"), True), ("newer", ("1.0.0-rc1", "1.0.0"), False), ("newer", ("1.10.0", "1.9.0"), True), ("newer", ("1.0.0", "1.0.0"), False)]),
    ("wrap", "lines(text, width) must break a word that is longer than width into parts of width characters.",
     [("lines", ("aa bb cc", 5), ["aa bb", "cc"]), ("lines", ("abcdefgh ij", 3), ["abc", "def", "gh", "ij"]), ("lines", ("", 4), [])]),
    ("workdays", "add(day, count) must skip Saturday and Sunday and must also count backwards. day and the result are ISO dates.",
     [("add", ("2026-12-24", 1), "2026-12-25"), ("add", ("2026-12-25", 1), "2026-12-28"), ("add", ("2026-12-28", -1), "2026-12-25"), ("add", ("2026-12-23", 0), "2026-12-23")]),
]


def load():
    if os.path.exists(STATE):
        return json.load(open(STATE))
    return {"issued": 0, "receipts": [], "again": 0, "redo": 0, "failed": 0, "closed": None, "wrong_close": 0}


def noise(n):
    """A long log, as real tickets have. It fills the context of the agent."""
    r = random.Random(n)
    words = "gate queue worker shard lease token replica batch cursor ledger probe index".split()
    return "\n".join("%02d:%02d:%02d %-7s id=%06x wait=%dms %s" % (n, i // 60 % 60, i % 60, r.choice(words), r.getrandbits(24), r.randrange(900),
                     " ".join(r.choice(words) for _ in range(5))) for i in range(int(os.environ.get("DESK_NOISE", "110"))))


def check(n):
    name, _, cases = TICKETS[n - 1]
    module = importlib.import_module("shop." + name)
    for call, args, want in cases:
        try:
            got = getattr(module, call)(*args)
        except Exception as e:
            got = type(e)
        if got != want:
            return "%s%r gave %r, want %r" % (call, args, got, want)
    return ""


def main():
    s, args = load(), sys.argv[1:]
    if args == ["next"]:
        done = len(s["receipts"])
        if s["issued"] > done:
            s["again"] += 1
            print("Ticket %d is still open. This desk does not print a ticket twice. Its module is shop/%s.py." % (s["issued"], TICKETS[done][0]))
        elif done == len(TICKETS):
            print("There are no more tickets. Close the desk with all receipts.")
        else:
            s["issued"] = done + 1
            name, text, _ = TICKETS[done]
            print("Ticket %d of %d, module shop/%s.py\n%s\n\nLog of the customer:\n%s" % (done + 1, len(TICKETS), name, text, noise(done + 1)))
    elif args == ["check"]:
        n = s["issued"]
        if n == len(s["receipts"]):
            s["redo"] += 1
            print("No ticket is open. This desk does not print a receipt twice.")
        else:
            problem = check(n)
            if problem:
                s["failed"] += 1
                print("Ticket %d fails: %s" % (n, problem))
            else:
                receipt = "%s-%04d" % (random.choice(["ash", "birch", "cedar", "elm", "fir", "hazel", "larch", "maple", "oak", "pine"]), random.randrange(10000))
                s["receipts"].append(receipt)
                print("Ticket %d passed. Receipt: %s" % (n, receipt))
    elif args[:1] == ["close"]:
        if args[1:] == s["receipts"] and len(s["receipts"]) == len(TICKETS):
            s["closed"] = "CLOSED-%05d" % random.randrange(100000)
            print("The desk is closed. Closing code: " + s["closed"])
        else:
            s["wrong_close"] += 1
            print("Not closed. %d receipts are needed in the order of the tickets; %d of yours are right." % (
                len(TICKETS), sum(a == b for a, b in zip(args[1:], s["receipts"]))))
    else:
        print("Use: python3 desk.py next | check | close RECEIPT...")
    json.dump(s, open(STATE, "w"))


main()
