"""Python checker (the second judge) for counter machine certificates. Follows Certificate Format v2 and uses only the standard library.

Usage: python -B checker.py < proof.json; prints one line of JSON and exits with status 0.
Exceeding 5 seconds or 1 GiB is not a certificate error (format 4.8): no stdout, one line on stderr, exit status 3.
End-of-line `#K:name` markers identify individual checks. The `mutate.py` harness disables them one at a time and requires an invalid certificate to be accepted as a result.
"""
import json
import os
import re
import sys
import threading
import time

if hasattr(sys, "set_int_max_str_digits"):
    sys.set_int_max_str_digits(0)

LIMIT = 1 << 20
CAP = 10 ** 256          # Treat larger values as too large for family-level matching.
HUGE = 10 ** 30          # An index with too many digits.
PRIME = (1 << 127) - 1   # Quickly rule out impossible levels; verify a match exactly.
SECONDS = 5.0
MEMORY = 1 << 30
UNFINISHED = {"time": "Check unfinished: time limit\n".encode(), "memory": "Check unfinished: memory limit\n".encode()}


class Unfinished(Exception):
    """The check did not finish. The argument is "time" or "memory"."""


class Reject(Exception):
    def __init__(self, reply):
        super().__init__(reply)
        self.reply = reply


def bad():
    raise Reject({"accepted": False, "code": "format"})


def within(deadline):
    if time.monotonic() > deadline:
        raise Unfinished("time")


# ---------------------------------------------------------------- Input (format 1)

class Num(str):
    """A JSON number in its original spelling."""


TOKEN = re.compile(r'"[^"\\]*(?:\\[\s\S][^"\\]*)*"?|[\[\]{}]')
SURROGATE = re.compile("[\ud800-\udfff]")
INDEX = re.compile(r"0|[1-9][0-9]*")
BIGNUM = r"(?:0|[1-9][0-9]{0,255})"
EXPR = re.compile(BIGNUM + "(?:," + BIGNUM + ")*")
INSTR = re.compile(r"(0|[1-9]|1[0-9]|2[0-5])(?:\+([A-Z*])|-([A-Z*])([A-Z*]))")


def pairs(items):
    out = {}
    for key, value in items:
        key = SURROGATE.sub("\ufffd", key)
        if key in out: bad()                                             #K:dup-key
        out[key] = value
    return out


def constant(_):
    bad()                                                                #K:nan


def load(data):
    if len(data) > LIMIT: bad()                                          #K:too-big
    try:
        text = data.decode("utf-8")
    except UnicodeDecodeError:
        bad()
    depth = 0
    for found in TOKEN.finditer(text):
        c = found.group()[0]
        if c in "[{":
            depth += 1
            if depth > 65: bad()
        elif c in "]}":
            depth -= 1
    try:
        root = json.loads(text, object_pairs_hook=pairs, parse_int=Num,
                          parse_float=Num, parse_constant=constant)
    except (ValueError, RecursionError):
        bad()
    stack = [(root, 0)]
    while stack:
        value, level = stack.pop()
        if level > 64: bad()                                             #K:nesting
        if type(value) is dict:
            stack.extend((v, level + 1) for v in value.values())
        elif type(value) is list:
            stack.extend((v, level + 1) for v in value)
    return root


def index(value):
    """An index."""
    if type(value) is not Num: bad()                                     #K:index-type
    if not INDEX.fullmatch(value): bad()                                 #K:index-text
    return int(value) if len(value) <= 25 else HUGE


def fields(value, need, may=()):
    if type(value) is not dict: bad()
    if not need <= value.keys(): bad()                                   #K:field-missing
    if value.keys() - need - set(may): bad()                             #K:field-extra


def array(value, low, high=None):
    """Without high, the caller checks each item against its corresponding count."""
    if type(value) is not list: bad()                                    #K:not-array
    if len(value) < low: bad()                                           #K:array-short
    if high is not None and len(value) > high: bad()                     #K:array-long
    return value


class Exprs:
    """Parse an expression as (constant, coefficient 0, ...), caching by text."""

    def __init__(self):
        self.seen = {}

    def __call__(self, text, params):
        if type(text) is not str: bad()                                  #K:expr-type
        if text.count(",") != params: bad()                              #K:expr-count
        found = self.seen.get(text)
        if found is None:
            if not EXPR.fullmatch(text): bad()                           #K:bignum
            found = self.seen[text] = tuple(map(int, text.split(",")))
        return found


# ---------------------------------------------------------------- Machine and families

def machine(text):
    parts = text.split("_", 26)
    if len(parts) > 26:
        return None
    names = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"[:len(parts)] + "*"
    code, top = {}, 0
    for name, part in zip(names, parts):
        found = INSTR.fullmatch(part)
        if not found:
            return None
        cell = int(found[1])
        x, y = found[2] or found[3], found[4]
        if x not in names or (y is not None and y not in names):
            return None
        code[name] = (cell, x, y)
        top = max(top, cell)
    return code, top + 1


class Lazy:
    """A set evaluated on demand; stop computing when a value repeats."""

    def __init__(self, values):
        self.seen, self.values = set(), values

    def __contains__(self, key):
        if key in self.seen:
            return True
        for value in self.values:
            if value in self.seen:
                break
            self.seen.add(value)
            if value == key:
                return True
        self.values = iter(())
        return False


class Family:
    def __init__(self, start, step):
        self.start, self.step, self.width = start, step, len(start)
        self.terms = [(row[0], [(k, a) for k, a in enumerate(row[1:]) if a]) for row in step]
        self.exact = [start]
        self._constants = self._iterates = self._residues = None

    def apply(self, values):
        return tuple(c + sum(a * values[k] for k, a in row) for c, row in self.terms)

    def level(self, t):
        while len(self.exact) <= t:
            self.exact.append(self.apply(self.exact[-1]))
        return self.exact[t]

    def capped(self, values):
        return tuple(min(v, CAP) for v in self.apply(values))

    def constants(self):
        """Yield levels 0 through 256 in order, clamping values to CAP."""
        now = tuple(min(v, CAP) for v in self.start)
        for _ in range(257):                                         #K:level-cap
            yield now
            now = self.capped(now)

    def iterates(self):
        """Yield (constant vector, coefficient matrix) for 0 through 256 applications of step."""
        w = self.width
        const = (0,) * w
        matrix = tuple(tuple(int(i == j) for j in range(w)) for i in range(w))
        for _ in range(257):                                         #K:step-cap
            yield const, matrix
            columns = list(zip(*matrix))
            matrix = tuple(tuple(min(sum(a * column[k] for k, a in row), CAP) for column in columns)
                           for _, row in self.terms)
            const = self.capped(const)

    def is_constant_level(self, key):
        if self._constants is None:
            self._constants = Lazy(self.constants())
        return key in self._constants

    def is_iterate(self, key):
        if self._iterates is None:
            self._iterates = Lazy(self.iterates())
        return key in self._iterates

    def is_level(self, values):
        """Check exactly whether values match one of levels 0 through 256."""
        if self._residues is None:
            table, now = {}, tuple(v % PRIME for v in self.start)
            for t in range(257):
                table.setdefault(now, []).append(t)
                now = tuple(v % PRIME for v in self.apply(now))
            self._residues = table
        for t in self._residues.get(tuple(v % PRIME for v in values), ()):
            if self.level(t) == values:
                return True
        return False


def families(value, exprs):
    found = []
    for item in array(value, 1, 64):
        fields(item, {"start", "step"})
        start = []
        for number in array(item["start"], 1, 8):
            if type(number) is not Num: bad()                            #K:start-type
            if not INDEX.fullmatch(number): bad()                        #K:start-text
            if len(number) > 256: bad()                                  #K:start-digits
            start.append(int(number))
        if start[0] != 0: bad()                                          #K:start-zero
        step = array(item["step"], len(start), len(start))
        found.append(Family(tuple(start), tuple(exprs(e, len(start)) for e in step)))
    return found


# ---------------------------------------------------------------- Expression substitution

def combine(expr, args, params):
    """Substitute args (each an expression in params parameters) into expr. Skip zero coefficients."""
    out = [0] * (params + 1)
    out[0] = expr[0]
    for j, a in enumerate(expr[1:]):
        if a:
            for k, v in enumerate(args[j]):
                if v:
                    out[k] += a * v
    return tuple(out)


def value_at(expr, point):
    return expr[0] + sum(a * v for a, v in zip(expr[1:], point) if a and v)


def shift(strings, families_, gone, removed):
    """Rewrite parameter gone in this branch. Its family group becomes concrete; if removed, later starts shift left by one."""
    out = []
    for s, f in strings:
        if s <= gone < s + families_[f].width: continue                  #K:degrade
        out.append((s - 1 if removed and s > gone else s, f))
    return tuple(out)


def branch(split, r, params, strings, fams):
    """Branch r of a split: (substitution function, new parameter count, new family groups)."""
    kind, i = split[0], split[1]
    if kind == "prefix" and r < split[2]:
        def change(e):
            return (e[0] + e[i + 1] * r,) + e[1:i + 1] + e[i + 2:]
        return change, params - 1, shift(strings, fams, i, True)
    if kind in ("prefix", "mod"):
        add, times = (split[2], 1) if kind == "prefix" else (r, split[2])

        def change(e):
            a = e[i + 1]
            if not a:
                return e
            return (e[0] + a * add,) + e[1:i + 1] + (a * times,) + e[i + 2:]
        return change, params, shift(strings, fams, i, False)
    if kind == "compare":
        dst, src, add = (i, split[2], 0) if r == 0 else (split[2], i, 1)

        def change(e):
            a = e[dst + 1]
            if not a:
                return e
            out = list(e)
            out[0] += a * add
            out[src + 1] += a
            return tuple(out)
        return change, params, shift(strings, fams, dst, False)
    fam = next(fams[f] for s, f in strings if s == i)
    w = fam.width
    if r == 0:
        def change(e):
            return (e[0] + sum(a * v for a, v in zip(e[i + 1:i + 1 + w], fam.start) if a),) + e[1:i + 1] + e[i + 1 + w:]
        rest = tuple((s - w if s > i else s, f) for s, f in strings if s != i)
        return change, params - w, rest

    def change(e):
        block = e[i + 1:i + 1 + w]
        if not any(block):
            return e
        const, out = e[0], [0] * w
        for a, (c, row) in zip(block, fam.terms):
            if a:
                const += a * c
                for k, v in row:
                    out[k] += a * v
        return (const,) + e[1:i + 1] + tuple(out) + e[i + 1 + w:]
    return change, params, strings


class Rest:
    """Remainder arguments for macro induction. Compose substitutions only when needed."""

    def __init__(self, exprs=None, parent=None, change=None):
        self.exprs, self.parent, self.change = exprs, parent, change

    def get(self):
        if self.exprs is None:
            self.exprs = [self.change(e) for e in self.parent.get()]
        return self.exprs


class Full:
    """Full arguments for again: the remainder first, then the new arguments."""

    def __init__(self, rest, args, width):
        self.rest, self.args, self.width = rest, args, width

    def __getitem__(self, j):
        return self.rest.get()[j] if j < self.width else self.args[j - self.width]


# ---------------------------------------------------------------- Counterexamples (format 4.7)

def compositions(total, parts):
    if parts < 2:
        if parts == 1:
            yield (total,)
        elif total == 0:
            yield ()
        return
    for first in range(total, -1, -1):
        for rest in compositions(total - first, parts - 1):
            yield (first,) + rest


def follow(split, values, strings, fams):
    """(c): Select the branch of this split for the point. Update values and strings (start -> (family, level)) in place."""
    kind, i = split[0], split[1]

    def degrade(at):
        for s, (f, _) in list(strings.items()):
            if s <= at < s + fams[f].width:
                del strings[s]

    def remove(at, count):
        del values[at:at + count]
        moved = {s - count if s > at else s: v for s, v in strings.items()}
        strings.clear()
        strings.update(moved)

    if kind == "level":
        f, t = strings[i]
        if t == 0:
            del strings[i]
            remove(i, fams[f].width)
            return 0
        strings[i] = (f, t - 1)
        values[i:i + fams[f].width] = fams[f].level(t - 1)
        return 1
    v = values[i]
    if kind == "prefix":
        degrade(i)
        if v < split[2]:
            remove(i, 1)
            return v
        values[i] = v - split[2]
        return split[2]
    if kind == "mod":
        degrade(i)
        values[i], r = divmod(v, split[2])
        return r
    j = split[2]
    if v >= values[j]:
        degrade(i)
        values[i] = v - values[j]
        return 0
    degrade(j)
    values[j] -= v + 1
    return 1


def points(item, route, fams, deadline, base):
    """Yield points that take route in the order from (b). For base, use only 0 in the first group."""
    parts = []
    at = 0
    widths = dict(item.groups or ())
    while at < item.arity:
        fam = widths.get(at)
        parts.append((at, fam))
        at += 1 if fam is None else fams[fam].width
    tried = 0
    for total in range(65):
        for levels in compositions(total, len(parts)):
            tried += 1                       # Discarded points, including those filtered by (e), count toward 2000.
            if tried > 2000:
                return
            if base and levels[0]:
                continue
            within(deadline)
            values, strings = [], {}
            for (s, f), t in zip(parts, levels):
                if f is None:
                    values.append(t)
                else:
                    values.extend(fams[f].level(t))
                    strings[s] = (f, t)
            for split, r in route:
                if follow(split, values, strings, fams) != r:
                    break
            else:
                yield values, strings


def zeros(params, one=None):
    return [1 if k == one else 0 for k in range(params)]


def unit_of_difference(left, right, params):
    """4.6: For the first differing register, use all zeros if constants differ. Otherwise set the parameter of the first differing coefficient to 1."""
    for a, b in zip(left, right):
        if a != b:
            if a[0] != b[0]:
                return zeros(params)
            return zeros(params, next(k for k in range(params) if a[k + 1] != b[k + 1]))


# ---------------------------------------------------------------- Proof

class Item:
    def __init__(self, value, is_macro, code, cells, fams, exprs):
        need = {"pc", "arity", "regs", "proof"} | ({"end"} if is_macro else set())
        fields(value, need, ("groups",))
        self.pc = value["pc"]
        if type(self.pc) is not str or self.pc not in code: bad()        #K:pc-letter
        self.arity = index(value["arity"])
        if self.arity > 24: bad()                                        #K:arity-max
        if is_macro and self.arity < 1: bad()                            #K:macro-arity-0
        self.regs = [exprs(e, self.arity) for e in array(value["regs"], cells, cells)]
        self.end = [exprs(e, self.arity) for e in array(value["end"], cells, cells)] if is_macro else None
        self.proof = value["proof"]
        self.groups = None
        if "groups" in value:
            found, free = [], 0
            for pair in array(value["groups"], 1):
                pair = array(pair, 2, 2)
                s, f = index(pair[0]), index(pair[1])
                if f >= len(fams): bad()                                 #K:group-family
                if s + fams[f].width > self.arity: bad()                 #K:group-inside
                if s < free: bad()                                       #K:group-order
                free = s + fams[f].width
                found.append((s, f))
            self.groups = tuple(found)


class Node:
    """The current state in one branch."""

    def __init__(self, params, strings, pc, regs, old, rest):
        self.params, self.strings, self.pc = params, strings, pc
        self.regs, self.old, self.rest = regs, old, rest


class Checker:
    def __init__(self, root):
        self.deadline = time.monotonic() + SECONDS
        self.exprs = Exprs()
        fields(root, {"machine", "entry", "shapes", "macros"}, ("families",))
        if type(root["machine"]) is not str: bad()                       #K:machine-type
        parsed = machine(root["machine"])
        if parsed is None: raise Reject({"accepted": False, "code": "machine"})  #K:machine-text
        self.code, self.cells = parsed
        self.fams = families(root["families"], self.exprs) if "families" in root else []
        self.macros = [Item(v, True, self.code, self.cells, self.fams, self.exprs)
                       for v in array(root["macros"], 0, 256)]
        self.shapes = [Item(v, False, self.code, self.cells, self.fams, self.exprs)
                       for v in array(root["shapes"], 0, 256)]
        self.entry = root["entry"]

    def run(self):
        for number, item in enumerate(self.macros):
            self.item, self.name, self.limit, self.kind = item, f"macro/{number}", number, "macro"
            self.macro()
        self.limit = len(self.macros)
        for number, item in enumerate(self.shapes):
            self.item, self.name, self.kind = item, f"shape/{number}", "shape"
            root = Node(item.arity, item.groups or (), item.pc, item.regs, None, None)
            self.prove(item.proof, root, ())
        self.item, self.name, self.kind = None, "entry", "entry"
        zero = [(0,)] * self.cells
        verdict = self.prove(self.entry, Node(0, (), "A", zero, None, None), ())
        return {"accepted": True, "verdict": "nonhalts" if self.shapes else verdict}

    # ---- Replies

    def fail(self, code, step, route, old, test, base=False):
        reply = {"accepted": False, "code": code,
                 "at": "/".join([self.name] + [str(r) for _, r in route]), "step": step}
        found = self.witness(code, route, old, test, base)
        if found is not None:
            reply["witness"] = [[str(v) for v in point] for point in found]
        raise Reject(reply)

    def witness(self, code, route, old, test, base):
        if self.kind == "entry":
            return [[]]
        if self.item.groups is None and code != "level":
            return old()
        reached = points(self.item, route, self.fams, self.deadline, base)
        if code == "branch":
            zero = other = None
            for values, strings in reached:
                if test(values, strings):
                    other = other or list(values)
                elif zero is None:
                    zero = list(values)
                if zero is not None and other is not None:
                    return [zero, other]
            return None
        for values, strings in reached:
            if test(values, strings):
                return [list(values)]
        return None

    # ---- Family-level matching (3.12)

    def merge(self, groups, args, strings):
        """Return the first group that fails to match as (arguments, family), or None."""
        for s, f in groups:
            fam = self.fams[f]
            block = args[s:s + fam.width]
            fixed = not any(any(e[1:]) for e in block)                   #K:level-constant
            if fixed and fam.is_constant_level(tuple(e[0] for e in block)):
                continue
            if any(self.grown(block, fam, at) for at, g in strings
                   if g == f):                                           #K:same-family
                continue
            return block, fam
        return None

    def grown(self, block, fam, at):
        w = fam.width
        if any(any(e[1:at + 1]) or any(e[at + w + 1:]) for e in block): return False  #K:level-outside
        key = (tuple(e[0] for e in block), tuple(e[at + 1:at + w + 1] for e in block))
        return fam.is_iterate(key)

    def check_level(self, groups, args, node, step, route):
        found = self.merge(groups, args, node.strings)
        if found:                                                        #K:level
            block, fam = found
            self.fail("level", step, route, None,
                      lambda v, s: not fam.is_level(tuple(value_at(e, v) for e in block)))

    def check_pc(self, want, node, step, route):
        if want != node.pc:
            self.fail("location", step, route, lambda: [zeros(node.params)], lambda v, s: True)

    def check_cells(self, left, right, step, route, params, base=False):
        if left != right:
            def test(v, s):  # Compare only differences, canceling identical large terms first.
                return any(value_at(d, v) for d in differences)

            differences = {tuple(x - y for x, y in zip(a, b)) for a, b in zip(left, right) if a != b}
            self.fail("register", step, route,
                      lambda: [unit_of_difference(left, right, params)], test, base)

    # ---- Macros

    def macro(self):
        item = self.item
        fam = None
        if item.groups and item.groups[0][0] == 0:
            fam = self.fams[item.groups[0][1]]
        width = fam.width if fam else 1
        start = fam.start if fam else (0,)

        def ground(e):
            return (e[0] + sum(a * v for a, v in zip(e[1:], start)),) + (0,) * width + e[1 + width:]

        left, right = [ground(e) for e in item.regs], [ground(e) for e in item.end]
        if left != right:                                                #K:base
            self.check_cells(left, right, 1, (), item.arity, True)

        if fam:
            rise = branch(("level", 0), 1, item.arity, item.groups, self.fams)[0]
        else:
            rise = branch(("prefix", 0, 1), 1, item.arity, item.groups or (), self.fams)[0]
        rest = [tuple(int(k == j + 1) for k in range(item.arity + 1)) for j in range(width)]
        self.width = width
        root = Node(item.arity, item.groups or (), item.pc,
                    [rise(e) for e in item.regs], [rise(e) for e in item.end], Rest(rest))
        self.prove(item.proof, root, ())

    # ---- Proof nodes

    def prove(self, node, now, route):
        if len(route) > 24: bad()                                        #K:depth
        within(self.deadline)
        if type(node) is not dict: bad()
        if "split" in node:  # Entry has no parameters, so every split fails the index check below.
            return self.split(node, now, route)
        return self.leaf(node, now, route)

    def split(self, node, now, route):
        fields(node, {"split", "cases"})
        split = array(node["split"], 1)
        kind = split[0]
        if kind not in ("prefix", "mod", "compare", "level"): bad()      #K:split-kind
        if len(split) != (2 if kind == "level" else 3): bad()            #K:split-length
        i = index(split[1])
        if i >= now.params: bad()                                        #K:split-index
        if kind == "level":
            fam = next((self.fams[f] for s, f in now.strings if s == i), None)
            if fam is None: bad()                                        #K:level-head
            count, split = 2, ("level", i)
        else:
            m = index(split[2])
            if kind == "prefix":
                if m > 256: bad()                                        #K:prefix-max
                count = m + 1
            elif kind == "mod":
                if m < 2: bad()                                          #K:mod-min
                if m > 256: bad()                                        #K:mod-max
                count = m
            else:
                if m >= now.params: bad()                                #K:compare-index
                if m == i: bad()                                         #K:compare-self
                count = 2
            split = (kind, i, m)
        cases = array(node["cases"], 0, count)
        if len(cases) < count:                                           #K:coverage
            self.missing(split, len(cases), now, route)
        for r, child in enumerate(cases):
            change, params, strings = branch(split, r, now.params, now.strings, self.fams)
            old = rest = None
            if self.kind == "macro":
                old = [change(e) for e in now.old]
                rest = Rest(parent=now.rest, change=change)
            below = Node(params, strings, now.pc, [change(e) for e in now.regs], old, rest)
            self.prove(child, below, route + ((split, r),))

    def missing(self, split, have, now, route):
        kind, i = split[0], split[1]

        def old():
            if kind != "compare":
                return [[have if k == i else 0 for k in range(now.params)]]
            return [zeros(now.params, split[2] if have else None)]

        def test(values, strings):
            return follow(split, list(values), dict(strings), self.fams) >= have

        self.fail("coverage", 1, route, old, test)

    # ---- Leaves

    def leaf(self, node, now, route):
        fields(node, {"steps", "target"})
        steps = array(node["steps"], 0, 2048)
        pc, regs, params = now.pc, list(now.regs), now.params
        progress, calls = False, []
        for number, step in enumerate(steps, 1):
            if not number & 127:
                within(self.deadline)
            now.pc = pc
            if step is None:
                if pc == "*":                                            #K:halted
                    self.fail("instruction", number, route, lambda: [zeros(params)], lambda v, s: True)
                cell, x, y = self.code[pc]
                expr = regs[cell]
                if y is None:
                    regs[cell], pc = (expr[0] + 1,) + expr[1:], x
                elif expr[0] >= 1:
                    regs[cell], pc = (expr[0] - 1,) + expr[1:], x
                else:
                    if any(expr):                                        #K:branch
                        self.branching(expr, number, params, route)
                    pc = y
                progress = True
                continue
            step = array(step, 1, 25)
            k = index(step[0])
            if k >= self.limit:                                          #K:dependency
                self.fail("dependency", number, route, lambda: [zeros(params)], lambda v, s: True)
            used = self.macros[k]
            args = [self.exprs(a, params) for a in array(step[1:], used.arity, used.arity)]
            self.check_level(used.groups or (), args, now, number, route)  #K:call-level
            self.check_pc(used.pc, now, number, route)                   #K:call-pc
            self.check_cells([combine(e, args, params) for e in used.regs], regs, number, route, params)  #K:call-cells
            regs = [combine(e, args, params) for e in used.end]
            calls.append(args[0])
            if args[0][0] >= 1:                                          #K:call-progress
                progress = True
        now.pc = pc
        last = len(steps) + 1
        target = node["target"]
        if self.kind == "entry":
            return self.finish(target, now, regs, last, route)
        if not progress:                                                 #K:progress
            # At this point the first argument of every macro call has a zero constant.
            # It is zero exactly when every contributing parameter is zero.
            used = {k for e in calls for k, a in enumerate(e[1:]) if a}
            self.fail("progress", last, route, lambda: [zeros(params)],
                      lambda v, s: not any(v[k] for k in used))
        if self.kind == "macro":
            self.again(target, now, regs, last, route)
        else:
            self.to_shape(target, now, regs, last, route)

    def branching(self, expr, number, params, route):
        first = next(k for k in range(params) if expr[k + 1])
        self.fail("branch", number, route, lambda: [zeros(params), zeros(params, first)],
                  lambda v, s: value_at(expr, v) != 0)

    def again(self, target, now, regs, last, route):
        item, width = self.item, self.width
        target = array(target, 1)
        if target[0] != "again": bad()                                   #K:again-word
        free = item.arity - width
        args = [self.exprs(a, now.params) for a in array(target[1:], free, free)]
        groups = [(s - width, f) for s, f in item.groups or () if s >= width]
        self.check_level(groups, args, now, last, route)                 #K:again-level
        self.check_pc(item.pc, now, last, route)                         #K:again-pc
        full = Full(now.rest, args, width)
        self.check_cells([combine(e, full, now.params) for e in item.regs], regs, last, route, now.params)  #K:again-regs
        self.check_cells([combine(e, full, now.params) for e in item.end], now.old, last, route, now.params)  #K:again-end

    def to_shape(self, target, now, regs, last, route):
        target = array(target, 1)
        number = index(target[0])
        if number >= len(self.shapes): bad()                             #K:shape-number
        shape = self.shapes[number]
        args = [self.exprs(a, now.params) for a in array(target[1:], shape.arity, shape.arity)]
        self.check_level(shape.groups or (), args, now, last, route)     #K:shape-level
        self.check_pc(shape.pc, now, last, route)                        #K:shape-pc
        self.check_cells([combine(e, args, now.params) for e in shape.regs], regs, last, route, now.params)  #K:shape-cells

    def finish(self, target, now, regs, last, route):
        if self.shapes:                                                  #K:rule-with-shapes
            self.to_shape(target, now, regs, last, route)
            return "nonhalts"
        if target == "halt" and type(target) is str:
            if now.pc != "*":                                            #K:halt-pc
                self.fail("location", last, route, None, None)
            return "halts"
        target = array(target, 2, 26)
        if target[0] != "rule": bad()                                    #K:rule-word
        k = index(target[1])
        if k >= len(self.macros):                                        #K:rule-exists
            self.fail("dependency", last, route, None, None)
        used = self.macros[k]
        args = [self.exprs(a, 0) for a in array(target[2:], used.arity, used.arity)]
        if args[0][0] < 1:                                               #K:rule-progress
            self.fail("progress", last, route, None, None)
        self.check_level(used.groups or (), args, now, last, route)      #K:rule-level
        self.check_pc(used.pc, now, last, route)                         #K:rule-pc
        self.check_cells([combine(e, args, 0) for e in used.regs], regs, last, route, 0)  #K:rule-cells
        return "rule"


def check(data):
    """Check a certificate and return a reply with stable field order; raise Unfinished on resource exhaustion."""
    try:
        return Checker(load(data)).run()
    except Reject as refused:
        return refused.reply
    except MemoryError:
        raise Unfinished("memory") from None


def cap_memory():
    """Attempt to cap this process's memory. Keep checking if the cap cannot be set."""
    try:
        if sys.platform == "win32":
            import ctypes
            from ctypes import wintypes

            class Basic(ctypes.Structure):
                _fields_ = [("a", ctypes.c_int64), ("b", ctypes.c_int64), ("flags", wintypes.DWORD),
                            ("c", ctypes.c_size_t), ("d", ctypes.c_size_t), ("e", wintypes.DWORD),
                            ("f", ctypes.c_size_t), ("g", wintypes.DWORD), ("h", wintypes.DWORD)]

            class Extended(ctypes.Structure):
                _fields_ = [("basic", Basic), ("io", ctypes.c_uint64 * 6), ("process", ctypes.c_size_t),
                            ("job", ctypes.c_size_t), ("peak1", ctypes.c_size_t), ("peak2", ctypes.c_size_t)]

            kernel = ctypes.WinDLL("kernel32", use_last_error=True)
            kernel.CreateJobObjectW.restype = wintypes.HANDLE
            kernel.GetCurrentProcess.restype = wintypes.HANDLE
            kernel.SetInformationJobObject.argtypes = [wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD]
            kernel.AssignProcessToJobObject.argtypes = [wintypes.HANDLE, wintypes.HANDLE]
            limits = Extended()
            limits.basic.flags, limits.process = 0x100, MEMORY
            job = kernel.CreateJobObjectW(None, None)
            kernel.SetInformationJobObject(job, 9, ctypes.byref(limits), ctypes.sizeof(limits))
            kernel.AssignProcessToJobObject(job, kernel.GetCurrentProcess())
        else:
            import resource
            resource.setrlimit(resource.RLIMIT_AS, (MEMORY, MEMORY))
    except Exception:
        pass


SPEAKING = threading.Lock()  # The watchdog and main thread may expire together. Only one may write.


def give_up(kind):
    SPEAKING.acquire()       # Never released: the thread that acquires it writes and exits the process.
    os.write(2, UNFINISHED[kind])
    os._exit(3)


def main():
    cap_memory()
    try:
        data = sys.stdin.buffer.read(LIMIT + 1)
        watchdog = threading.Timer(SECONDS, give_up, ("time",))  # Enforce the deadline even if a stage does not check it.
        watchdog.daemon = True
        watchdog.start()
        answer = check(data)
        watchdog.cancel()
        SPEAKING.acquire()   # If the watchdog is writing, wait for it to exit without writing to stdout.
    except Unfinished as stopped:
        give_up(stopped.args[0])
    except MemoryError:
        give_up("memory")
    print(json.dumps(answer, separators=(",", ":")))


if __name__ == "__main__":
    main()
