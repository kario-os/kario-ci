#!/usr/bin/env python3
"""Write location/borders.txt: the countries' outlines location.Country
looks a position up in, offline.

From Natural Earth's admin-0 countries at 1:10m as China sees them (public
domain; a release of github.com/nvkelso/natural-earth-vector, its point of
view edition geojson/ne_10m_admin_0_countries_chn.geojson, the owner's
choice for every SKU, 2026-12-23), each country by its ISO_A2_EH (France
and Norway, which ISO_A2 leaves -99, included). That edition draws Taiwan
in China's outline; its polygons there, those the default edition
(ne_10m_admin_0_countries.geojson, same release) gives the feature whose
ISO_A2 is CN-TW, point for point, are CN-TW here, Taiwan's ISO 3166-2
code: a part of China, whose emergency numbers telephonyd takes from
Taiwan's networks' mobile country code (466). Hong Kong and Macau, which
that edition keeps apart, stay HK and MO. The areas it gives no code
(Bir Tawil, the bases on Cyprus, Scarborough Reef) are no country's
here. 1:50m puts Shenzhen's centre in Hong Kong and loses Macau and
Monaco, so the finer outlines are taken and simplified
(Douglas-Peucker): land borders, and coasts within NEAR of another
country's (Singapore's and Johor's, Macau's and Zhuhai's), to BORDER;
other coasts, which only tell land from sea and which Country takes with
a margin of a territorial sea, to COAST; a small island to a part of its
size, so it keeps a shape (one too small for STEP goes). Each ring is cut where its neighbours change,
so both sides of a border are simplified the same way. Run it again after
a Natural Earth release, with the commit it is taken at, which the file's
header names:

    git -C natural-earth-vector show REV:geojson/ne_10m_admin_0_countries_chn.geojson > chn.geojson
    git -C natural-earth-vector show REV:geojson/ne_10m_admin_0_countries.geojson > countries.geojson
    python3 location/borders.py chn.geojson countries.geojson REV > location/borders.txt
"""
import json
import math
import re
import sys

# Degrees. STEP: the grid the points are rounded to (about 220 m). NEAR is
# above COAST, so no coast simplified to COAST reaches another country's
# land.
STEP = 0.002
BORDER = 0.005
COAST = 0.1
NEAR = 0.12
# A ring is simplified to at most this part of its extent.
SMALL = 3


def polygons(feature):
    g = feature["geometry"]
    return g["coordinates"] if g["type"] == "MultiPolygon" else [g["coordinates"]]


def outline(poly):
    return tuple(tuple(p) for p in poly[0])


def subdivisions(default):
    """The ISO 3166-2 code (ISO_A2 CN-TW) of each polygon, by its outline,
    of the default edition's features that have one."""
    out = {}
    for f in default["features"]:
        code = f["properties"]["ISO_A2"]
        if re.fullmatch(r"[A-Z]{2}-[A-Z0-9]{1,3}", code):
            for poly in polygons(f):
                out[outline(poly)] = code
    return out


def rings(geojson, parts):
    """(ISO 3166 code, ring) for each ring of each country, in the file's
    order, a polygon of parts (subdivisions) of its country under its
    code; a ring is its points as (lat, lon) in STEPs, not closed."""
    left = dict(parts)
    for f in geojson["features"]:
        iso = f["properties"]["ISO_A2_EH"]
        if not re.fullmatch(r"[A-Z]{2}", iso):
            continue
        for poly in polygons(f):
            code = parts.get(outline(poly), "")
            if code.startswith(iso + "-"):
                left.pop(outline(poly), None)
            else:
                code = iso
            for ring in poly:
                pts = []
                for lon, lat in ring:
                    p = (round(lat / STEP), round(lon / STEP))
                    if not pts or p != pts[-1]:
                        pts.append(p)
                while len(pts) > 1 and pts[-1] == pts[0]:
                    pts.pop()
                if len(pts) >= 3:
                    yield code, pts
    # A subdivision must not turn into its country, or into nothing, when a
    # release redraws it: its own emergency numbers would go.
    if left:
        poly, code = next(iter(left.items()))
        sys.exit("borders.py: %s's polygon at %.3f, %.3f is no polygon of its country's here" % (code, poly[0][1], poly[0][0]))


def distance(p, a, b):
    (py, px), (ay, ax), (by, bx) = p, a, b
    dx, dy = bx - ax, by - ay
    if dx == 0 and dy == 0:
        return math.hypot(px - ax, py - ay)
    t = max(0.0, min(1.0, ((px - ax) * dx + (py - ay) * dy) / (dx * dx + dy * dy)))
    return math.hypot(px - ax - t * dx, py - ay - t * dy)


def simplify(pts, tol):
    """Douglas-Peucker on an open run; its ends stay."""
    if len(pts) < 3 or tol <= 0:
        return pts
    keep = [False] * len(pts)
    keep[0] = keep[-1] = True
    stack = [(0, len(pts) - 1)]
    while stack:
        i, j = stack.pop()
        far, at = -1.0, -1
        for k in range(i + 1, j):
            d = distance(pts[k], pts[i], pts[j])
            if d > far:
                far, at = d, k
        if far > tol:
            keep[at] = True
            stack += [(i, at), (at, j)]
    return [p for p, k in zip(pts, keep) if k]


def encode(v):
    """One number in Google's encoded polyline format."""
    v = ~(v << 1) if v < 0 else v << 1
    out = ""
    while v >= 0x20:
        out += chr((0x20 | (v & 0x1F)) + 63)
        v >>= 5
    return out + chr(v + 63)


def main():
    if len(sys.argv) != 4 or not re.fullmatch(r"[0-9a-f]{40}", sys.argv[3]):
        sys.exit("usage: borders.py ne_10m_admin_0_countries_chn.geojson ne_10m_admin_0_countries.geojson COMMIT"
                 " (the natural-earth-vector commit both are taken at, 40 hex digits)")
    with open(sys.argv[2], encoding="utf-8") as f:
        parts = subdivisions(json.load(f))
    with open(sys.argv[1], encoding="utf-8") as f:
        all_rings = list(rings(json.load(f), parts))
    owners = {}
    for iso, pts in all_rings:
        for p in pts:
            owners.setdefault(p, set()).add(iso)
    cell = round(NEAR / STEP)
    near = {}
    for p, isos in owners.items():
        near.setdefault((p[0] // cell, p[1] // cell), set()).update(isos)

    def kind(iso, p):
        """What a point is: a border (the countries it is on), a coast near
        another country, or another coast."""
        if len(owners[p]) > 1:
            return tuple(sorted(owners[p]))
        cy, cx = p[0] // cell, p[1] // cell
        others = set().union(*(near.get((cy + i, cx + j), set()) for i in (-1, 0, 1) for j in (-1, 0, 1)))
        return "near" if others - {iso} else "coast"

    print("# Written by location/borders.py from Natural Earth's admin-0 countries at 1:10m")
    print("# (public domain; github.com/nvkelso/natural-earth-vector at %s," % sys.argv[3])
    print("# China's point of view, geojson/ne_10m_admin_0_countries_chn.geojson, Taiwan's")
    print("# polygons in it told by geojson/ne_10m_admin_0_countries.geojson); do not edit.")
    print("# A line is a ring of a country's outline: the country (ISO 3166-1), or for")
    print("# Taiwan, which that edition draws in China, CN-TW (ISO 3166-2), then its")
    print("# points, latitude and longitude in steps of %g degree, each the difference" % STEP)
    print("# from the point before, in Google's encoded polyline format.")
    for iso, pts in all_rings:
        kinds = [kind(iso, p) for p in pts]
        ys, xs = [p[0] for p in pts], [p[1] for p in pts]
        cap = max(max(ys) - min(ys), max(xs) - min(xs)) / SMALL

        def tol(k):
            return min((COAST if k == "coast" else BORDER) / STEP, cap)

        # A run of one kind is simplified between its own ends, which stay,
        # and so is a ring of one kind (Lesotho, South Africa's hole)
        # between its lowest point and itself: the same on either side of
        # a border, whichever way each ring goes.
        start = next((i for i in range(len(pts)) if kinds[i] != kinds[i - 1]), None)
        if start is None:
            low = pts.index(min(pts))
            out = simplify(pts[low:] + pts[:low + 1], tol(kinds[0]))[:-1]
        else:
            pts, kinds = pts[start:] + pts[:start], kinds[start:] + kinds[:start]
            out = []
            i = 0
            while i < len(pts):
                j = i + 1
                while j < len(pts) and kinds[j] == kinds[i]:
                    j += 1
                out += simplify(pts[i:j], tol(kinds[i]))
                i = j
        if len(out) < 3:
            continue
        line, py, px = iso + " ", 0, 0
        for y, x in out:
            line += encode(y - py) + encode(x - px)
            py, px = y, x
        print(line)


if __name__ == "__main__":
    main()
