"""Turn rule text into a certificate. This only proposes a proof; two independent checkers decide whether it counts.
let P=0:2P+1          Family declaration: start at 0 and apply 2P+1 for each next level. Letters on the same line share a level: let k=0:k+1, S=0:2S+k
B [j,0,k,n] -> B [j+n,0,k+n,0]     Rule with n as its turn count. Without n, induct on the level of a family letter.
shape B [n+1,0,n,0]   A shape that execution always returns to.
stdin: {"machine":"0+A","known":[],"lines":["shape A [n]"],"gap":""}; known holds prior board lines and gap is optional.
One unproved line invalidates the batch. The reply reports each line separately.
For tallying, "without" excludes listed rules and "lenient" skips unproved lines rather than invalidating the batch."""
import json
import random
import re
import sys
import time

HEAD_STEPS = 1900
RUN_STEPS = 200000


def parse_m(s):
    out = []
    for t in s.split('_'):
        m = re.fullmatch(r'(\d+)([+-])(.)(.?)', t)
        out.append((int(m[1]), m[2] == '+', m[3], m[4]))
    return out


def pexpr(s, names):
    v = [0] * (len(names) + 1)
    for t in s.replace(' ', '').replace('-', '+-').split('+'):
        if not t:
            continue
        m = re.fullmatch(r'(-?\d*)([a-zA-Z]?)', t)
        if not m or (m[2] and m[1].startswith('-')):
            raise ValueError('expected a constant plus nonnegative multiples of letters: ' + s)
        if m[2]:
            v[names.index(m[2]) + 1] += int(m[1] or 1)
        else:
            v[0] += int(m[1])
    if v[0] < 0:
        raise ValueError('this register expression may be negative: ' + s)
    return tuple(v)


def pframe(s):
    m = re.fullmatch(r'\s*([A-Z])\s*\[(.*)\]\s*', s)
    if not m:
        raise ValueError('expected a frame such as B [a,n,c] in B [a,n,c] -> B [a+n,0,c+n]')
    return m[1], m[2].split(',')


def letters(xs):
    seen = []
    for c in ''.join(xs):
        if c.isalpha() and c not in seen:
            seen.append(c)
    return seen


def add(a, b):
    return tuple(x + y for x, y in zip(a, b))


def sub_(e, basis, ar):               # Substitute basis[i] for parameter i in e.
    r = [e[0]] + [0] * ar
    for c, b in zip(e[1:], basis):
        if c:
            for j, x in enumerate(b):
                r[j] += c * x
    return tuple(r)


def ident(ar):
    return [tuple([0] + [1 if j == i else 0 for j in range(ar)]) for i in range(ar)]


def const(c, ar):
    return tuple([c] + [0] * ar)


def txt(e):
    return ','.join(map(str, e))


def shift(fam, vals, ar):
    return [sub_(row, vals, ar) for row in fam[1]]


def tops(fams, g, ctx, ar, deep=9):
    """Candidate arguments for g=(start, family): a fixed level or an advance from a current parameter of the same family."""
    fam = fams[g[1]]
    m = len(fam[0])
    out = []
    for at, f in ctx:
        if f != g[1]:
            continue
        v = [ident(ar)[at + q] for q in range(m)]
        for _ in range(deep):
            out.append(v)
            v = shift(fam, v, ar)
    v = [const(x, ar) for x in fam[0]]
    for _ in range(deep):
        out.append(v)
        v = shift(fam, v, ar)
    return out


def fitg(fams, frame, regs, ar, count, want, ctx):
    """Match family parameters by substituting those registers before matching the others."""
    if not want:
        return fit(frame, regs, ar, count)
    k = len(frame[0]) - 1
    (at, f) = want[0]
    m = len(fams[f][0])
    hint = None
    for v in tops(fams, want[0], ctx, ar):
        fr, rg, ok = [], [], True
        for row, r in zip(frame, regs):
            r = tuple(r)
            for q in range(m):
                r = tuple(x - row[1 + at + q] * y for x, y in zip(r, v[q]))
            fr.append(row[:1 + at] + row[1 + at + m:])
            rg.append(r)
            if any(x < 0 for x in r):
                ok = False
        if not ok:
            continue
        w2 = [(a - m, g) for a, g in want[1:]]
        if k == m:
            args = [] if all(r == const(row[0], ar) for r, row in zip(rg, fr)) else None
            h = None
        else:
            args, h = fitg(fams, fr, rg, ar, count and at > 0, w2, ctx)
        if args is not None:
            return args[:at] + v + args[at:], None
        hint = hint or h
    return None, None


def fit(frame, regs, ar, count):
    """Find args such that frame(args)==regs, or return None. If count=True, maximize parameter 0, the turn count."""
    k = len(frame[0]) - 1
    hint = None
    trials = [None]
    if count:
        trials = [r for r in range(len(frame)) if frame[r][1] > 0]
    for tr in trials:
        args = [None] * k
        ok = True
        if tr is not None:
            c = frame[tr][1]
            e = add(regs[tr], const(-frame[tr][0], ar))
            if e[0] < 0:
                continue
            own = [i for i in range(1, k) if frame[tr][i + 1]]
            if any(x % c for x in e[1:]):
                hint = hint or next((('mod', i, c) for i, x in enumerate(e[1:]) if x % c), None)
                continue
            if e[0] % c and (len(own) != 1 or frame[tr][own[0] + 1] != 1):
                continue
            args[0] = tuple(x // c for x in e)
            for i in own:
                args[i] = const(e[0] % c, ar)      # Assign the remainder to the other letter in this register.
        for _ in range(k + 1):
            for r, row in enumerate(frame):
                un = [i for i in range(k) if row[i + 1] and args[i] is None]
                if len(un) > 1:
                    continue
                e = add(regs[r], const(-row[0], ar))
                for i in range(k):
                    if row[i + 1] and args[i] is not None:
                        e = tuple(x - row[i + 1] * y for x, y in zip(e, args[i]))
                if un:
                    c = row[un[0] + 1]
                    if any(x < 0 for x in e):
                        neg = [i for i, x in enumerate(e[1:]) if x < 0]
                        pos = [i for i, x in enumerate(e[1:]) if x > 0]
                        if neg and pos:
                            hint = hint or ('compare', pos[0], neg[0])
                        elif e[0] < 0 and pos:
                            hint = hint or ('prefix', pos[0], 1)
                        ok = False
                        break
                    if any(x % c for x in e):
                        hint = hint or next((('mod', i, c) for i, x in enumerate(e[1:]) if x % c), None)
                        ok = False
                        break
                    args[un[0]] = tuple(x // c for x in e)
                elif any(e):
                    ok = False
                    break
            if not ok:
                break
        if ok:
            args = [const(0, ar) if a is None else a for a in args]
            if [sub_(row, args, ar) for row in frame] == list(regs):
                return args, None
    return None, hint


class Prover:
    def __init__(s, m):
        s.m = parse_m(m)
        s.text = m
        s.size = max(o[0] for o in s.m) + 1
        s.lib = []
        s.shapes = []
        s.fams = []
        s.own = {}
        s.skip = set()

    def around(s, attempt):
        """Try all board rules, then skip each in turn, then use only primitive steps."""
        first = None
        n = len(s.lib)
        began = time.monotonic()
        for skip in [set()] + [{i} for i in reversed(range(n))] + [set(range(n))]:
            if first and time.monotonic() - began > 1:
                break                 # Do not let one false line consume the entire 5-second batch budget.
            s.skip = skip
            try:
                return attempt()
            except (ValueError, AssertionError, RecursionError, KeyError, IndexError, TypeError) as error:
                first = first or error
            finally:
                s.skip = set()
        raise first

    def walk(s, start_pc, regs, ar, close, avail, depth, ctx, limit=400):
        """Walk from regs to a state recognized by close(), splitting cases as needed."""
        root = (regs, ar)
        steps = []
        pc = start_pc
        prog = False
        regs = list(regs)

        def split(h):
            if depth > 7:
                raise ValueError('split depth limit reached at %s %s' % (pc, s.show(regs)))
            kind, i, j = h
            cases = []
            g = next(((a, f) for a, f in ctx if a <= i < a + len(s.fams[f][0])), None)
            if g:
                kind, i = 'level', g[0]
            n = {'prefix': j + 1, 'mod': j, 'compare': 2, 'level': 2}[kind]
            for b in range(n):
                basis = ident(ar)
                a2 = ar
                c2 = list(ctx)
                if kind == 'level':
                    fam = s.fams[g[1]]
                    m = len(fam[0])
                    if b == 0:
                        a2 = ar - m
                        c2 = [(a - m if a > i else a, f) for a, f in ctx if a != i]
                        basis = [const(fam[0][q - i], a2) if i <= q < i + m else ident(a2)[q - m if q > i else q] for q in range(ar)]
                    else:
                        basis[i:i + m] = shift(fam, basis[i:i + m], ar)
                elif kind == 'prefix' and b < j:
                    a2 = ar - 1
                    c2 = [(a - 1 if a > i else a, f) for a, f in ctx]
                    basis = [const(b, a2) if q == i else ident(a2)[q - (q > i)] for q in range(ar)]
                elif kind == 'prefix':
                    basis[i] = add(basis[i], const(j, ar))
                elif kind == 'mod':
                    basis[i] = tuple([b] + [j * x for x in ident(ar)[i][1:]])
                elif b == 0:
                    basis[i] = add(basis[i], basis[j])
                else:
                    basis[j] = add(add(basis[j], basis[i]), const(1, ar))
                    c2 = [(a, f) for a, f in ctx if not a <= j < a + len(s.fams[f][0])]
                cases.append(s.walk(start_pc, [sub_(e, basis, a2) for e in root[0]], a2, close(basis, a2), avail, depth + 1, c2, limit))
            return {'split': [kind, i] if kind == 'level' else [kind, i, j], 'cases': cases}

        done = close(None, ar)
        while len(steps) < limit:
            if prog:
                t = done(pc, regs, ar, ctx)
                if t:
                    return {'steps': steps, 'target': t}
            if pc == '*':
                raise ValueError('execution halted at ' + s.show(root[0]))
            used = False
            for idx in reversed(range(avail)):
                mc = s.lib[idx]
                if mc['pc'] != pc or idx in s.skip:
                    continue
                args, hint = fitg(s.fams, mc['regs'], regs, ar, not (mc['groups'] and mc['groups'][0][0] == 0), mc['groups'], ctx)
                if args is None:
                    if hint:
                        return split(hint)
                    continue
                if not any(args[0]):
                    continue
                if args[0][0] == 0:     # Zero turns may be possible; split that case first.
                    return split(('prefix', next(i for i, x in enumerate(args[0][1:]) if x), 1))
                steps.append([idx] + [txt(a) for a in args])
                regs = [sub_(e, args, ar) for e in mc['end']]
                prog = used = True
                break
            if used:
                continue
            r, inc, a, b = s.m[ord(pc) - 65]
            if inc:
                regs[r] = add(regs[r], const(1, ar))
                pc = a
            elif regs[r][0] > 0:
                regs[r] = add(regs[r], const(-1, ar))
                pc = a
            elif any(regs[r]):
                return split(('prefix', next(i for i, x in enumerate(regs[r][1:]) if x), 1))
            else:
                pc = b
            steps.append(None)
            prog = True
        raise ValueError('did not return to the shape within %d steps; reached %s %s' % (limit, pc, s.show(regs)))

    def show(s, regs):
        return '[' + ', '.join(txt(e) for e in regs) + ']'

    def names(s, xs, lead=False):
        out = []
        for c in letters(xs):
            if c in out:
                continue
            out += s.fams[s.own[c]][2] if c in s.own else [c]
        if lead:
            head = ['n'] if 'n' in out and 'n' not in s.own else next((s.fams[s.own[c]][2] for c in out if c in s.own), None)
            if not head:
                raise ValueError('a rule needs n as its turn count or a family letter declared with let')
            out = head + [c for c in out if c not in head]
        g = []
        i = 0
        while i < len(out):
            if out[i] in s.own:
                g.append((i, s.own[out[i]]))
                i += len(s.fams[s.own[out[i]]][2])
            else:
                i += 1
        return out, g

    def family(s, line):
        nm = []
        st = []
        up = []
        for part in line.split(','):
            m = re.fullmatch(r'\s*([a-zA-Z])\s*=\s*(\d+)\s*:(.*)', part)
            if not m or m[1] == 'n' or m[1] in s.own:
                raise ValueError('expected a family such as let P=0:2P+1; reserve n for the turn count and do not reuse letters')
            nm.append(m[1])
            st.append(int(m[2]))
            up.append(m[3])
        if st[0]:
            raise ValueError('the first letter on a family line must start at 0')
        s.fams.append((st, [pexpr(x, nm) for x in up], nm))
        for c in nm:
            s.own[c] = len(s.fams) - 1

    def statement(s, line):
        """Parse a rule as (address, start, end, parameter count, family groups)."""
        if line.count('->') != 1:
            raise ValueError('expected a rule such as B [a,n,c] -> B [a+n,0,c+n]')
        l, r = line.split('->')
        pc, a = pframe(l)
        pc2, b = pframe(r)
        if pc != pc2:
            raise ValueError('a rule must start and end at the same instruction')
        if ord(pc) - 65 >= len(s.m):
            raise ValueError('no such instruction: ' + pc)
        if len(a) != s.size or len(b) != s.size:
            raise ValueError('expected %d registers' % s.size)
        nm, G = s.names(a, True)
        if any(c not in nm for c in letters(b)):
            raise ValueError('the end uses a letter not present in the start')
        return pc, [pexpr(x, nm) for x in a], [pexpr(x, nm) for x in b], len(nm), G

    def rule(s, line):
        pc, F, E, ar, G = s.statement(line)
        fam = s.fams[G[0][1]] if G and G[0][0] == 0 else None
        m = len(fam[0]) if fam else 1
        z = ident(ar)
        z[:m] = [const(x, ar) for x in fam[0]] if fam else [const(0, ar)]
        if [sub_(e, z, ar) for e in F] != [sub_(e, z, ar) for e in E]:
            raise ValueError('for zero turns the start and end must be identical')
        up = ident(ar)
        up[:m] = shift(fam, up[:m], ar) if fam else [add(up[0], const(1, ar))]

        def mk(left, goal):
            def close(basis, a2):
                if basis is None:
                    def done(p, regs, a3, ctx):
                        if p != pc:
                            return None
                        rest = [tuple([row[0]] + list(row[1 + m:])) for row in F]
                        tgt = [tuple(x - sum(F[i][1 + q] * left[q][w] for q in range(m)) for w, x in enumerate(regs[i])) for i in range(len(F))]
                        if any(x < 0 for t in tgt for x in t):
                            return None
                        args = fitg(s.fams, rest, tgt, a3, False, [(a - m, g) for a, g in G if a >= m], ctx)[0] if ar > m else ([] if tgt == [const(row[0], a3) for row in F] else None)
                        if args is None:
                            return None
                        if [sub_(e, left + args, a3) for e in E] != goal:
                            return None
                        return ['again'] + [txt(x) for x in args]
                    return done
                return mk([sub_(x, basis, a2) for x in left], [sub_(g, basis, a2) for g in goal])
            return close
        proof = s.around(lambda: s.walk(pc, [sub_(e, up, ar) for e in F], ar, mk(ident(ar)[:m], [sub_(e, up, ar) for e in E]), len(s.lib), 0, G))
        s.lib.append({'pc': pc, 'arity': ar, 'regs': F, 'end': E, 'proof': proof, 'groups': G})

    def follows(s, line):
        """A rule already reachable using existing rules is not new, even with a repackaged turn count."""
        pc, F, E, ar, G = s.statement(line)
        steps_pc, regs = pc, list(F)
        for _ in range(64):
            if steps_pc == pc and regs == E:
                return True
            used = False
            for mc in reversed(s.lib):
                if mc['pc'] != steps_pc:
                    continue
                args, _ = fitg(s.fams, mc['regs'], regs, ar, not (mc['groups'] and mc['groups'][0][0] == 0), mc['groups'], G)
                if args is None or not any(args[0]):
                    continue
                regs = [sub_(e, args, ar) for e in mc['end']]
                used = True
                if steps_pc == pc and regs == E:
                    return True
            if not used:
                r, inc, a, b = s.m[ord(steps_pc) - 65]
                if inc:
                    regs[r] = add(regs[r], const(1, ar))
                    steps_pc = a
                elif regs[r][0] > 0:
                    regs[r] = add(regs[r], const(-1, ar))
                    steps_pc = a
                elif any(regs[r]):
                    return False
                else:
                    steps_pc = b
                if steps_pc == '*':
                    return False
        return False

    def shape(s, line):
        pc, a = pframe(line)
        nm, G = s.names(a)
        if ord(pc) - 65 >= len(s.m) or len(a) != s.size:
            raise ValueError('the shape must use an existing instruction and %d registers' % s.size)
        s.shapes.append({'pc': pc, 'arity': len(nm), 'regs': [pexpr(x, nm) for x in a], 'groups': G})

    def families(s):
        return [{'start': f[0], 'step': [txt(x) for x in f[1]]} for f in s.fams]

    def dump(s, d):
        out = {'pc': d['pc'], 'arity': d['arity'], 'regs': [txt(e) for e in d['regs']], 'proof': d['proof']}
        if d['groups']:
            out['groups'] = [list(g) for g in d['groups']]
        if 'end' in d:
            out['end'] = [txt(e) for e in d['end']]
        return out

    def certificate(s, shapes, macros, entry):
        out = {'machine': s.text, 'entry': entry, 'shapes': shapes, 'macros': macros}
        if s.fams:
            out['families'] = s.families()
        return out

    def step(s, pc, r):
        c, inc, a, b = s.m[ord(pc) - 65]
        if inc:
            r[c] += 1
            return a
        if r[c]:
            r[c] -= 1
            return a
        return b

    def finish(s):
        def close(basis, a2):
            def done(p, regs, ar, ctx=()):
                for i, S in enumerate(s.shapes):
                    if S['pc'] != p:
                        continue
                    if S['arity'] == 0:
                        if [const(e[0], ar) for e in S['regs']] == list(regs):
                            return [i]
                        continue
                    args, _ = fitg(s.fams, S['regs'], regs, ar, False, S['groups'], ctx)
                    if args is not None:
                        return [i] + [txt(a) for a in args]
            return done if basis is None else close
        for S in s.shapes:
            S['proof'] = s.around(lambda: s.walk(S['pc'], S['regs'], S['arity'], close, len(s.lib), 0, S['groups']))
        pc, r, n = 'A', [0] * s.size, 0
        while n < HEAD_STEPS:
            t = close(None, 0)(pc, [(x,) for x in r], 0)
            if t:
                break
            pc = s.step(pc, r)
            n += 1
            if pc == '*':
                raise ValueError('this machine halts from the all-zero start')
        else:
            raise ValueError('the all-zero start did not reach the shape within %d steps' % HEAD_STEPS)
        return s.certificate([s.dump(x) for x in s.shapes], [s.dump(x) for x in s.lib], {'steps': [None] * n, 'target': t})

    def receipt(s, k):
        """Submit just one rule and its helper macros, with an actual entry walk to its head for at least one turn."""
        need = set()

        def refs(node):
            if 'cases' in node:
                for child in node['cases']:
                    refs(child)
                return
            for item in node['steps']:
                if item is not None and item[0] not in need:
                    need.add(item[0])
                    refs(s.lib[item[0]]['proof'])
        need.add(k)
        refs(s.lib[k]['proof'])
        order = sorted(need)
        renumber = {old: new for new, old in enumerate(order)}

        def rewrite(node):
            if 'cases' in node:
                return {'split': node['split'], 'cases': [rewrite(c) for c in node['cases']]}
            return {'steps': [None if x is None else [renumber[x[0]]] + x[1:] for x in node['steps']], 'target': node['target']}
        macros = []
        for old in order:
            item = s.dump(s.lib[old])
            item['proof'] = rewrite(item['proof'])
            macros.append(item)
        rule = s.lib[k]
        pc, r = 'A', [0] * s.size
        for n in range(HEAD_STEPS + 1):
            if pc == rule['pc']:
                count = not (rule['groups'] and rule['groups'][0][0] == 0)
                args, _ = fitg(s.fams, rule['regs'], [(x,) for x in r], 0, count, rule['groups'], [])
                if args is not None and args[0][0] >= 1:
                    return s.certificate([], macros, {'steps': [None] * n, 'target': ['rule', renumber[k]] + [txt(a) for a in args]})
            pc = s.step(pc, r)
            if pc == '*':
                break
        raise ValueError('rule proved, but its head was not reached from the start within %d steps for at least one turn' % HEAD_STEPS)

    def probe(s, line, tries=12, seed=1):
        """Run the actual machine and return (sample matches, a halting counterexample or None)."""
        pc, F, E, ar, G = s.statement(line)
        rng = random.Random(seed)
        hits = 0
        for t in range(tries):
            v = []
            groups = dict(G)
            q = 0
            while q < ar:
                if q in groups:
                    fam = s.fams[groups[q]]
                    z = list(fam[0])
                    for _ in range(rng.randrange(1, 4)):
                        z = [row[0] + sum(c * x for c, x in zip(row[1:], z)) for row in fam[1]]
                    v += z
                    q += len(z)
                else:
                    v.append(rng.randrange(1, 4) if q == 0 else rng.randrange(4))
                    q += 1

            def ev(e):
                return e[0] + sum(c * x for c, x in zip(e[1:], v))
            r = [ev(e) for e in F]
            goal = [ev(e) for e in E]
            here = pc
            for _ in range(RUN_STEPS):
                here = s.step(here, r)
                if here == '*':
                    return hits, {'from': '%s %s' % (pc, [ev(e) for e in F]), 'wanted': '%s %s' % (pc, goal), 'got': 'halted %s' % r}
                if here == pc and r == goal:
                    hits += 1
                    break
        return hits, None


ERRORS = (ValueError, AssertionError, RecursionError, KeyError, IndexError, TypeError)
FAMILY_LINE = re.compile(r'^let[ \t]')
SHAPE_LINE = re.compile(r'^shape[ \t]')


def is_rule_line(line):
    return not (FAMILY_LINE.match(line) or SHAPE_LINE.match(line))


def take(p, line):
    family = FAMILY_LINE.match(line)
    shape = SHAPE_LINE.match(line)
    if family:
        p.family(line[family.end():])
    elif shape:
        p.shape(line[shape.end():])
    else:
        p.rule(line)


def clean(lines):
    return [x for x in (str(x).split('#')[0].strip() for x in lines) if x]


def said(p, line):
    """Return what the rule states, independent of letter names."""
    pc, F, E, _, _ = p.statement(line)
    return pc, tuple(F), tuple(E)


def prove(request):
    p = Prover(request['machine'])
    for line in clean((request.get('known') or [])):
        take(p, line)          # Board lines passed both checkers. Failure here means the board is invalid.
    reply = {'ok': True, 'lines': [], 'rules': [], 'certificate': None}
    lenient = bool(request.get('lenient'))
    new = []
    norm = {''.join(x.split()) for x in clean((request.get('known') or [])) if FAMILY_LINE.match(x)}
    batch = [x for x in clean((request.get('lines') or [])) if not (FAMILY_LINE.match(x) and ''.join(x.split()) in norm)]
    others = set()
    for line in clean(request.get('without') or []):
        if is_rule_line(line):
            try:
                others.add(said(p, line))
            except ERRORS:
                pass
    for line in batch:
        row = {'line': line, 'ok': True, 'why': ''}
        try:
            is_rule = is_rule_line(line)
            if is_rule and others and said(p, line) in others:
                row['why'] = 'excluded because another household wrote this rule'
            elif is_rule and p.follows(line):
                row['why'] = 'already reachable using existing rules; not a new rule'
            else:
                take(p, line)
                if is_rule:
                    new.append((len(p.lib) - 1, line))
        except ERRORS as error:
            row['ok'], row['why'] = False, str(error)
            reply['ok'] = lenient
            if '->' in line:
                try:
                    hits, counter = p.probe(line)
                    if counter:
                        row['counterexample'] = counter
                except ERRORS:
                    pass
        reply['lines'].append(row)
    if reply['ok']:
        for index, line in new:
            item = {'line': line, 'families': [x for x in clean((request.get('known') or []) + batch) if FAMILY_LINE.match(x)]}
            try:
                item['certificate'] = p.receipt(index)
            except ERRORS as error:
                item['why'] = str(error)
            reply['rules'].append(item)
        if p.shapes:
            try:
                reply['certificate'] = p.finish()
            except ERRORS as error:
                reply['whole'] = str(error)
    gap = str(request.get('gap') or '').strip()
    if gap:
        try:
            q = Prover(request['machine'])
            for line in clean((request.get('known') or [])) + [x for x in batch if FAMILY_LINE.match(x)]:
                family = FAMILY_LINE.match(line)
                if family:
                    try:
                        q.family(line[family.end():])
                    except ERRORS:
                        pass
            hits, counter = q.probe(gap)
            if counter:
                reply['gap'] = {'ok': False, 'why': 'the gap rule is false', 'counterexample': counter}
            elif not hits:
                reply['gap'] = {'ok': False, 'why': 'no matches in the sampled execution; gap not recorded'}
            else:
                reply['gap'] = {'ok': True, 'why': 'conjecture: %d matches in the sampled execution' % hits}
        except ERRORS as error:
            reply['gap'] = {'ok': False, 'why': str(error)}
    return reply


if __name__ == '__main__':
    sys.stdin.reconfigure(encoding='utf-8')
    sys.stdout.reconfigure(encoding='utf-8')
    print(json.dumps(prove(json.load(sys.stdin)), ensure_ascii=False, separators=(',', ':')))
