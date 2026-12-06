#!/usr/bin/env python3
"""Watch this repo's GitHub Actions runs and releases without the gh CLI.

Talks to the public GitHub REST API with the standard library only. The repo
is public, so no token is needed; GITHUB_TOKEN, when set, is sent to raise
the rate limit (60 requests/hour without it) and is never printed.

Without a token every request counts against those 60, even a conditional
one (ETag) that answers 304: GitHub only waives a 304 for an authenticated
request. So `run` paces its polls to the quota left: it reads it first from
/rate_limit (free), then from each response's X-RateLimit-* headers, and waits
long enough between polls that the requests left last until the reset, keeping
a few for a failure report and a release check. Without a token that is about
one poll a minute; a long run (the studio's) then takes several calls (exit 3).

    actions.py run <workflow.yml> <ref> [--max-wait SECONDS] [--interval SECONDS]
        Wait for the push run of <workflow.yml> for <ref>, a tag (v1.16.0) or
        a branch (main) whose current commit is the one to watch. It finds the
        run for that commit (retrying while it has not appeared yet), then
        polls until it completes or --max-wait elapses (default 540s, under a
        10-minute tool timeout).

    actions.py release <tag>
        Show a published release: draft/prerelease flags and asset names.

Exit codes: 0 success (run succeeded / release found), 1 the run did not
succeed, 2 no run or release found, 3 still running, not found yet or waiting
for the quota when --max-wait elapsed (call again), 4 API error (rate limit,
network).
"""

import argparse
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request

API = "https://api.github.com"


def slug():
    url = subprocess.run(["git", "remote", "get-url", "origin"], capture_output=True, text=True, check=True).stdout.strip()
    m = re.search(r"github\.com[:/]([^/]+/[^/]+?)(?:\.git)?$", url)
    if not m:
        sys.exit(f"actions: origin is not a GitHub remote: {url}")
    return m.group(1)


def commit_of(ref):
    # A tag pushed by a release script exists locally too; fall back to the remote.
    out = subprocess.run(["git", "rev-parse", "--verify", "--quiet", f"{ref}^{{commit}}"], capture_output=True, text=True)
    if out.returncode == 0:
        return out.stdout.strip()
    out = subprocess.run(["git", "ls-remote", "origin", f"refs/tags/{ref}^{{}}", f"refs/tags/{ref}", f"refs/heads/{ref}"],
                         capture_output=True, text=True, check=True).stdout.split()
    if not out:
        sys.exit(f"actions: {ref} is neither a local ref nor on origin")
    return out[0]


_etags = {}
_rate = {}  # "remaining" and "reset" (epoch seconds) of the core quota, when known

# Requests `run` never spends on polling: a failure report (jobs) and a
# follow-up `release` check must still fit in the quota.
RESERVE = 3


def _note_rate(headers):
    if headers is not None and headers.get("X-RateLimit-Remaining") is not None:
        _rate["remaining"] = int(headers["X-RateLimit-Remaining"])
        _rate["reset"] = int(headers.get("X-RateLimit-Reset", "0"))


def refresh_rate():
    """Reads the core quota from /rate_limit, which does not count against it."""
    req = urllib.request.Request(API + "/rate_limit", headers={"User-Agent": "release-manager-agent"})
    token = os.environ.get("GITHUB_TOKEN")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            core = json.load(resp)["resources"]["core"]
            _rate["remaining"], _rate["reset"] = int(core["remaining"]), int(core["reset"])
    except (urllib.error.URLError, KeyError, ValueError):
        pass  # unknown: pace by --interval alone until a response says


def exhausted():
    """True when the quota is known to have no request to spare."""
    remaining = _rate.get("remaining")
    return remaining is not None and remaining - RESERVE <= 0


def pause(interval, now=None):
    """Seconds to wait before the next request: at least interval, and long
    enough that the requests left, less RESERVE, last until the quota resets
    (until the reset itself when none are spare)."""
    remaining, reset = _rate.get("remaining"), _rate.get("reset")
    if remaining is None or not reset:
        return interval
    window = max(0, reset - (time.time() if now is None else now))
    spare = remaining - RESERVE
    if spare <= 0:
        return window + 1
    return max(interval, window / spare)


def wait_until(seconds, deadline):
    """Sleeps seconds, or until deadline if sooner; False when it hit the deadline."""
    if time.time() + seconds >= deadline:
        time.sleep(max(0, deadline - time.time()))
        return False
    time.sleep(seconds)
    return True


def get(path):
    """GET path; returns (status, json). Reuses the last body on a 304."""
    req = urllib.request.Request(API + path, headers={
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
        "User-Agent": "release-manager-agent",
    })
    token = os.environ.get("GITHUB_TOKEN")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    if path in _etags:
        req.add_header("If-None-Match", _etags[path][0])
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            _note_rate(resp.headers)
            body = json.load(resp)
            if resp.headers.get("ETag"):
                _etags[path] = (resp.headers["ETag"], body)
            return resp.status, body
    except urllib.error.HTTPError as e:
        _note_rate(e.headers)
        if e.code == 304:
            return 200, _etags[path][1]
        if e.code == 404:
            return 404, None
        remaining = e.headers.get("X-RateLimit-Remaining")
        if e.code in (403, 429) and remaining == "0":
            reset = int(e.headers.get("X-RateLimit-Reset", "0"))
            print(f"rate limit exhausted; resets in {max(0, reset - int(time.time()))}s "
                  "(set GITHUB_TOKEN to raise it)", file=sys.stderr)
        else:
            print(f"API error {e.code} on {path}: {e.read()[:300]!r}", file=sys.stderr)
        sys.exit(4)
    except urllib.error.URLError as e:
        print(f"network error on {path}: {e.reason}", file=sys.stderr)
        sys.exit(4)


LATER = "later"  # find_run: the deadline came before the run or the 3-minute verdict


def find_run(repo, workflow, ref, sha, deadline, interval):
    """The newest push run of workflow for sha; None when none appeared after
    at least 3 tries over 3 minutes; LATER when deadline came first."""
    path = f"/repos/{repo}/actions/workflows/{workflow}/runs?event=push&head_sha={sha}&per_page=20"
    start, tries = time.time(), 0
    while True:
        _, body = get(path)
        tries += 1
        runs = [r for r in (body or {}).get("workflow_runs", []) if r.get("head_branch") == ref]
        if runs:
            return max(runs, key=lambda r: r["id"])  # newest
        if tries >= 3 and time.time() - start >= 180:
            return None
        if not wait_until(pause(min(15, interval)), deadline):
            return LATER


def report_failure(repo, run_id):
    _, body = get(f"/repos/{repo}/actions/runs/{run_id}/jobs?per_page=100")
    for job in (body or {}).get("jobs", []):
        if job.get("conclusion") not in ("success", "skipped", None):
            steps = [s["name"] for s in job.get("steps", []) if s.get("conclusion") not in ("success", "skipped", None)]
            print(f"  job {job['name']!r}: {job['conclusion']}" + (f" at step {steps[0]!r}" if steps else "") + f" — {job['html_url']}")


def cmd_run(args):
    repo = slug()
    sha = commit_of(args.ref)
    deadline = time.time() + args.max_wait
    refresh_rate()
    if exhausted():
        if not wait_until(pause(0), deadline):
            print(f"waiting for the API quota to reset (in {int(pause(0))}s); call again")
            return 3
    # A just-pushed ref's run can take a while to be created.
    run = find_run(repo, args.workflow, args.ref, sha, deadline, args.interval)
    if run is LATER:
        print(f"no {args.workflow} push run for {args.ref} ({sha[:7]}) found yet; call again")
        return 3
    if run is None:
        print(f"no {args.workflow} push run for {args.ref} ({sha[:7]}) yet")
        return 2
    run_id = run["id"]
    print(f"run {run_id}: {run['html_url']}")
    last = None
    while True:
        _, run = get(f"/repos/{repo}/actions/runs/{run_id}")
        state = (run["status"], run.get("conclusion"))
        if state != last:
            print(f"  status={run['status']} conclusion={run.get('conclusion')}", flush=True)
            last = state
        if run["status"] == "completed":
            if run.get("conclusion") == "success":
                return 0
            report_failure(repo, run_id)
            return 1
        if not wait_until(pause(args.interval), deadline):
            print("still running; call again to keep waiting")
            return 3


def cmd_release(args):
    status, rel = get(f"/repos/{slug()}/releases/tags/{args.tag}")
    if status == 404:
        # Drafts are invisible without a token: the studio's release shows up once published.
        print(f"no published release for {args.tag}")
        return 2
    print(f"{rel['html_url']}\n  draft={rel['draft']} prerelease={rel['prerelease']} assets={len(rel['assets'])}")
    for a in rel["assets"]:
        print(f"  - {a['name']} ({a['size']} bytes)")
    return 0


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("run")
    r.add_argument("workflow")
    r.add_argument("ref")
    r.add_argument("--max-wait", type=int, default=540)
    r.add_argument("--interval", type=int, default=30)
    r.set_defaults(fn=cmd_run)
    rel = sub.add_parser("release")
    rel.add_argument("tag")
    rel.set_defaults(fn=cmd_release)
    args = p.parse_args()
    sys.exit(args.fn(args))


if __name__ == "__main__":
    main()
