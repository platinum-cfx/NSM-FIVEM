#!/usr/bin/env python3
"""SIXM local-stack smoke test: register a unique user, log in, then GET the key
endpoints and assert each returns 200 with the expected markers.

Usage: USER=nta PASS=sixm2026r08 TARGET=http://127.0.0.1:8097 \
       python3 scripts/local-smoketest.py /tmp/smoke.txt /tmp/cookies.txt
"""
import os
import sys
import urllib.parse
import urllib.request
import http.cookiejar

target = os.environ.get("TARGET", "http://127.0.0.1:8097").rstrip("/")
user = os.environ.get("SMOKE_USER", "nta")
pw = os.environ.get("SMOKE_PASS", "sixm2026r08")
report = sys.argv[1] if len(sys.argv) > 1 else "/tmp/smoke.txt"
jarfile = sys.argv[2] if len(sys.argv) > 2 else "/tmp/cj.txt"

cj = http.cookiejar.MozillaCookieJar(jarfile)
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
results = []


def post(path, fields):
    try:
        body = urllib.parse.urlencode(fields).encode()
        req = urllib.request.Request(target + path, data=body, method="POST")
        req.add_header("Content-Type", "application/x-www-form-urlencoded")
        r = opener.open(req, timeout=15)
        results.append((f"POST {path}", r.status, "PASS" if r.status == 200 else "FAIL", []))
    except Exception as e:
        results.append((f"POST {path}", getattr(e, "code", 0), "FAIL", [str(e)[:80]]))


def get(path, must=()):
    try:
        r = opener.open(target + path, timeout=15)
        code, body = r.status, r.read().decode("utf-8", "replace")
        ok = code == 200 and all(m in body for m in must)
        results.append((path, code, "PASS" if ok else "FAIL", [m for m in must if m not in body]))
    except Exception as e:
        results.append((path, getattr(e, "code", 0), "FAIL", [str(e)[:80]]))


# 1. register (may already exist) then login
post("/register", {"username": user, "password": pw, "email": f"{user}@sixm.local"})
post("/login", {"login": user, "password": pw})
cj.save(ignore_discard=True, ignore_expires=True)

# 2. endpoint sweep — real routes only
get("/", must=("SIXM",))
get("/docs")
get("/support")
get("/status")
get("/forum")
post("/forum/new", {"title": "smoke: forum post ok", "content": "automated smoke test post — safe to delete", "category": "bazaar", "tags": ""})
get("/u/nta~")
get("/u/nta~/badges")
get("/users")
get("/hosting")
get("/hosting/create")
get("/hosting/manage")
get("/dashboard")
get("/account")

# 3. report
fails = [r for r in results if r[2] != "PASS"]
lines = [f"{r[1]:>3} {r[2]:<4} {r[0]}" + (f"  missing={r[3]}" if r[3] else "") for r in results]
lines.append(f"\n{len(results) - len(fails)}/{len(results)} PASS")
open(report, "w").write("\n".join(lines) + "\n")
print("\n".join(lines))
sys.exit(1 if fails else 0)
