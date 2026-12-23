#!/usr/bin/env python3
"""List the open pull requests of a GitHub milestone and who needs to act on each.

Writes a plain-text report meant to be pasted into a Slack channel.

    hack/pr-status.py --milestone v0.3.0
    hack/pr-status.py --milestone v0.3.0 --output /tmp/status.txt --repo owner/name

Authentication: a token from GITHUB_TOKEN or GH_TOKEN, otherwise `gh auth token`.

How a pull request is read:

* An approval counts only when it was given on the current head commit.
* A review is stale when commits were pushed after it, when it was dismissed,
  or when the reviewer was asked to review again. Stale reviewers are asked for
  a new review.
* A "changes requested" review on the current head commit is the author's to
  address.
* With fewer than --required-approvals current approvals, the code owners of
  the changed files (from CODEOWNERS on the default branch) are listed as the
  people who should review, leaving out the author and anyone already named.

The report ends with the open pull requests that were opened in the last
--recent-hours hours and have no milestone yet, with their status.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

DEFAULT_REPO = "amd-enterprise-ai/aim-engine"
GRAPHQL_URL = "https://api.github.com/graphql"
CODEOWNERS_PATHS = (".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS")

PR_QUERY = """
query($search: String!, $cursor: String) {
  search(query: $search, type: ISSUE, first: 25, after: $cursor) {
    pageInfo { hasNextPage endCursor }
    nodes {
      ... on PullRequest {
        number
        title
        url
        isDraft
        mergeable
        headRefOid
        author { login }
        commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
        latestOpinionatedReviews(first: 50) {
          nodes { state author { login } commit { oid } }
        }
        reviewRequests(first: 50) {
          nodes {
            requestedReviewer {
              __typename
              ... on User { login }
              ... on Team { slug }
            }
          }
        }
        files(first: 100) { totalCount nodes { path } }
      }
    }
  }
}
"""

CODEOWNERS_QUERY = """
query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    %s
  }
}
""" % "\n    ".join(
    'f%d: object(expression: "HEAD:%s") { ... on Blob { text } }' % (i, path)
    for i, path in enumerate(CODEOWNERS_PATHS)
)


# --------------------------------------------------------------------------
# GitHub access
# --------------------------------------------------------------------------


def find_token() -> str:
    for name in ("GITHUB_TOKEN", "GH_TOKEN"):
        if os.environ.get(name):
            return os.environ[name]
    try:
        out = subprocess.run(
            ["gh", "auth", "token"], capture_output=True, text=True, check=True
        )
        if out.stdout.strip():
            return out.stdout.strip()
    except (OSError, subprocess.CalledProcessError):
        pass
    sys.exit("No GitHub token: set GITHUB_TOKEN (or GH_TOKEN), or log in with `gh auth login`.")


def graphql(token: str, query: str, variables: dict) -> dict:
    request = urllib.request.Request(
        GRAPHQL_URL,
        data=json.dumps({"query": query, "variables": variables}).encode(),
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(request, timeout=60) as response:
            body = json.load(response)
    except urllib.error.HTTPError as err:
        sys.exit("GitHub API error %s: %s" % (err.code, err.read().decode(errors="replace")[:500]))
    except urllib.error.URLError as err:
        sys.exit("Cannot reach GitHub: %s" % err.reason)
    if body.get("errors"):
        sys.exit("GitHub API error: " + "; ".join(e.get("message", "?") for e in body["errors"]))
    return body["data"]


def milestone_search(repo: str, milestone: str) -> str:
    return 'repo:%s is:pr is:open milestone:"%s"' % (repo, milestone.replace('"', '\\"'))


def recent_without_milestone_search(repo: str, hours: int) -> str:
    since = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(hours=hours)
    return "repo:%s is:pr is:open no:milestone created:>=%s" % (
        repo, since.strftime("%Y-%m-%dT%H:%M:%SZ"))


def fetch_pull_requests(token: str, search: str) -> list[dict]:
    pull_requests, cursor = [], None
    while True:
        page = graphql(token, PR_QUERY, {"search": search, "cursor": cursor})["search"]
        pull_requests += [node for node in page["nodes"] if node]
        if not page["pageInfo"]["hasNextPage"]:
            break
        cursor = page["pageInfo"]["endCursor"]
    return sorted(pull_requests, key=lambda pr: pr["number"])


def fetch_codeowners(token: str, repo: str) -> str:
    owner, name = repo.split("/", 1)
    repository = graphql(token, CODEOWNERS_QUERY, {"owner": owner, "name": name})["repository"]
    for i in range(len(CODEOWNERS_PATHS)):
        blob = repository.get("f%d" % i)
        if blob and blob.get("text"):
            return blob["text"]
    return ""


def fetch_names(token: str, logins: set[str]) -> dict[str, str]:
    """Display names for the logins; a login without one maps to itself."""
    users = sorted(login for login in logins if re.fullmatch(r"[A-Za-z0-9-]+", login))
    names = {login: login for login in logins}
    if not users:
        return names
    fields = "\n".join(
        'u%d: user(login: "%s") { name }' % (i, login) for i, login in enumerate(users)
    )
    request = urllib.request.Request(
        GRAPHQL_URL,
        data=json.dumps({"query": "query {\n%s\n}" % fields}).encode(),
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(request, timeout=60) as response:
            data = json.load(response).get("data") or {}
    except (urllib.error.URLError, ValueError):
        return names  # Names are a nicety; fall back to logins.
    for i, login in enumerate(users):
        user = data.get("u%d" % i)
        if user and user.get("name"):
            names[login] = user["name"]
    return names


# --------------------------------------------------------------------------
# CODEOWNERS
# --------------------------------------------------------------------------


def parse_codeowners(text: str) -> list[tuple[re.Pattern, list[str]]]:
    rules = []
    for line in text.splitlines():
        line = line.split("#", 1)[0].strip()
        if not line:
            continue
        pattern, *owners = line.split()
        rules.append((_pattern_to_regex(pattern), [o.lstrip("@") for o in owners]))
    return rules


def _pattern_to_regex(pattern: str) -> re.Pattern:
    """Translate a CODEOWNERS (gitignore-style) pattern into a regex on repo paths."""
    anchored = pattern.startswith("/") or "/" in pattern.rstrip("/")
    directory = pattern.endswith("/")
    pattern = pattern.strip("/")
    out, i = "", 0
    while i < len(pattern):
        if pattern.startswith("**/", i):
            out, i = out + "(?:.*/)?", i + 3
        elif pattern.startswith("**", i):
            out, i = out + ".*", i + 2
        elif pattern[i] == "*":
            out, i = out + "[^/]*", i + 1
        elif pattern[i] == "?":
            out, i = out + "[^/]", i + 1
        else:
            out, i = out + re.escape(pattern[i]), i + 1
    prefix = "" if anchored else "(?:.*/)?"
    # A pattern names a file or a directory; a directory owns everything below it.
    suffix = "/.*" if directory else "(?:/.*)?"
    return re.compile("^" + prefix + out + suffix + "$")


def owners_for(paths: list[str], rules: list[tuple[re.Pattern, list[str]]]) -> list[str]:
    """Code owners of the paths, in CODEOWNERS order. The last matching rule wins per path."""
    found: list[str] = []
    for path in paths:
        for regex, owners in reversed(rules):
            if regex.match(path):
                found += [o for o in owners if o not in found]
                break
    return found


# --------------------------------------------------------------------------
# Deciding who acts
# --------------------------------------------------------------------------


def analyse(pr: dict, rules: list, required_approvals: int) -> dict:
    """Return the status line and the list of (who, action) for one pull request."""
    author = (pr.get("author") or {}).get("login") or "ghost"
    head = pr["headRefOid"]
    rerequested = set()
    for node in pr["reviewRequests"]["nodes"]:
        reviewer = node.get("requestedReviewer") or {}
        if reviewer.get("login"):
            rerequested.add(reviewer["login"])

    approved, changes_requested, stale = [], [], []
    for review in pr["latestOpinionatedReviews"]["nodes"]:
        login = (review.get("author") or {}).get("login")
        if not login or login == author:
            continue
        on_head = (review.get("commit") or {}).get("oid") == head
        state = review["state"]
        if state == "DISMISSED" or not on_head or login in rerequested:
            stale.append(login)
        elif state == "APPROVED":
            approved.append(login)
        elif state == "CHANGES_REQUESTED":
            changes_requested.append(login)

    checks = ((pr["commits"]["nodes"] or [{}])[0].get("commit") or {}).get("statusCheckRollup") or {}
    ci = checks.get("state")
    conflicts = pr.get("mergeable") == "CONFLICTING"
    missing = max(0, required_approvals - len(approved))

    actions: list[tuple[list[str], str]] = []
    if pr["isDraft"]:
        actions.append(([author], "finish the draft and mark it ready for review"))
    if conflicts:
        actions.append(([author], "resolve the merge conflicts"))
    if ci in ("FAILURE", "ERROR"):
        actions.append(([author], "fix the failing checks"))
    if changes_requested:
        actions.append(([author], "make the changes requested by {%s}" % "}, {".join(changes_requested)))
    if stale:
        actions.append((stale, "submit a new review (the previous one is stale)"))

    owners_note = ""
    if missing and not pr["isDraft"]:
        paths = [f["path"] for f in pr["files"]["nodes"]]
        taken = {author, *approved, *changes_requested, *stale}
        candidates = [o for o in owners_for(paths, rules) if o not in taken]
        # Reviewers someone already asked for come first.
        pending = [r for r in sorted(rerequested) if r not in taken and r not in candidates]
        candidates = pending + candidates
        still_missing = max(0, missing - len(stale) - len(changes_requested))
        if still_missing and candidates:
            actions.append((candidates, "review (code owners; %d more approval%s needed)"
                            % (missing, "" if missing == 1 else "s")))
        elif still_missing:
            owners_note = "no code owner covers the changed files, so any maintainer can review"
            actions.append(([], "%d more approval%s needed — %s"
                            % (missing, "" if missing == 1 else "s", owners_note)))
        if pr["files"]["totalCount"] > len(paths):
            owners_note = "code owners taken from the first %d of %d changed files" % (
                len(paths), pr["files"]["totalCount"])

    if not actions:
        if ci == "PENDING":
            actions.append(([author], "merge once the checks finish"))
        else:
            actions.append(([author], "merge"))

    if pr["isDraft"]:
        status = "Draft"
    elif changes_requested:
        status = "Changes requested"
    elif missing:
        status = "Needs review"
    else:
        status = "Approved"
    status += " (%d/%d approvals" % (len(approved), required_approvals)
    if ci:
        status += ", checks %s" % {"SUCCESS": "passing", "FAILURE": "failing", "ERROR": "failing",
                                   "PENDING": "running", "EXPECTED": "running"}.get(ci, ci.lower())
    if conflicts:
        status += ", merge conflicts"
    status += ")"

    return {"author": author, "status": status, "actions": actions, "note": owners_note,
            "people": {author, *approved, *changes_requested, *stale,
                       *(p for who, _ in actions for p in who)}}


# --------------------------------------------------------------------------
# Report
# --------------------------------------------------------------------------


def render(repo: str, milestone: str, pull_requests: list[dict], results: list[dict],
           names: dict[str, str], recent: list[dict] | None = None,
           recent_results: list[dict] | None = None, recent_hours: int = 24) -> str:
    def name(login: str) -> str:
        return names.get(login, login)

    def join(people: list[str]) -> str:
        return ", ".join(name(p) for p in people)

    today = datetime.date.today().isoformat()
    lines = ["*PR status for milestone %s* — %s, %s" % (milestone, repo, today)]
    if not pull_requests:
        lines += ["", "No open pull requests in this milestone."]
    else:
        lines.append("%d open pull request%s"
                     % (len(pull_requests), "" if len(pull_requests) == 1 else "s"))

    for pr, result in zip(pull_requests, results):
        lines += ["",
                  "*#%d %s* (by %s)" % (pr["number"], pr["title"], name(result["author"])),
                  pr["url"],
                  "Status: " + result["status"]]
        for who, action in result["actions"]:
            action = re.sub(r"\{([^}]+)\}", lambda m: name(m.group(1)), action)
            lines.append("• %s: %s" % (join(who), action) if who else "• " + action)
        if result["note"] and not any(result["note"] in a for _, a in result["actions"]):
            lines.append("  (%s)" % result["note"])

    if recent is not None:
        lines += ["", "*Opened in the last %d hours, no milestone yet*" % recent_hours]
        if not recent:
            lines.append("None.")
        for pr, result in zip(recent, recent_results or []):
            lines += ["• #%d %s (by %s) — %s" % (pr["number"], pr["title"],
                                                  name(result["author"]), result["status"]),
                      "  " + pr["url"]]
    return "\n".join(lines) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--milestone", required=True, help="milestone title, e.g. v0.3.0")
    parser.add_argument("--repo", default=DEFAULT_REPO, help="owner/name (default: %(default)s)")
    parser.add_argument("--output", help="report file (default: pr-status-<milestone>.txt)")
    parser.add_argument("--required-approvals", type=int, default=2,
                        help="approvals a pull request needs (default: %(default)s)")
    parser.add_argument("--recent-hours", type=int, default=24,
                        help="also list open pull requests without a milestone opened within "
                             "this many hours (default: %(default)s)")
    args = parser.parse_args()

    token = find_token()
    pull_requests = fetch_pull_requests(token, milestone_search(args.repo, args.milestone))
    recent = fetch_pull_requests(
        token, recent_without_milestone_search(args.repo, args.recent_hours))
    rules = parse_codeowners(fetch_codeowners(token, args.repo))
    results = [analyse(pr, rules, args.required_approvals) for pr in pull_requests]
    recent_results = [analyse(pr, rules, args.required_approvals) for pr in recent]
    names = fetch_names(token, {p for r in results for p in r["people"]}
                        | {r["author"] for r in recent_results})
    report = render(args.repo, args.milestone, pull_requests, results, names,
                    recent, recent_results, args.recent_hours)

    output = args.output or "pr-status-%s.txt" % re.sub(r"[^A-Za-z0-9._-]+", "-", args.milestone)
    with open(output, "w", encoding="utf-8") as handle:
        handle.write(report)
    print("Wrote %s (%d in the milestone, %d recent without a milestone)"
          % (output, len(pull_requests), len(recent)))


if __name__ == "__main__":
    main()
