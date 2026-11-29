"""Check the committed GetTok delta against its reviewed upstream inventory.

The guard runs on a full Git checkout. It reads committed objects rather than
the working tree, never fetches a remote, and reports both missing and
unreviewed entries. A reviewed inventory is not a substitute for code review.
"""
import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

INVENTORY = "gettok/fork-boundary.json"
MIGRATIONS = "backend/migrations/"
SHA = re.compile(r"[0-9a-f]{40}")
NEW_MIGRATION = re.compile(r"[0-9]{3}_gettok_[a-z0-9]+(?:_[a-z0-9]+)*\.sql")
LEGACY = (
    "317_central_identity_sessions.sql",
    "318_central_identity_closures.sql",
    "319_central_identity_lifecycle_inbox.sql",
)


def git(root, *args):
    """Read Git objects without shell expansion or network access."""
    return subprocess.check_output(["git", "-C", str(root), *args])


def commit(root, value):
    """Require a complete, immutable commit identifier in the checkout."""
    if not isinstance(value, str) or not SHA.fullmatch(value):
        raise ValueError(f"invalid commit SHA: {value!r}")
    actual = git(root, "rev-parse", "--verify", value + "^{commit}").decode().strip()
    if actual != value:
        raise ValueError(f"not a commit: {value}")
    return actual


def delta(root, base, head):
    """Return exact status/path pairs; renames become deletion and addition."""
    raw = git(root, "diff", "--name-status", "--no-renames", "-z", base, head, "--")
    if not raw:
        return {}
    fields = raw.decode("utf-8").rstrip("\0").split("\0")
    if len(fields) % 2:
        raise ValueError("unexpected git diff record")
    return {path: status for status, path in zip(fields[::2], fields[1::2])}


def product_migrations(root, ref):
    """Identify product-owned migration names from the committed tree."""
    names = git(root, "ls-tree", "-r", "--name-only", "-z", ref, "--", MIGRATIONS)
    return {
        path for path in names.decode().split("\0")
        if path.removeprefix(MIGRATIONS) in LEGACY
        or NEW_MIGRATION.fullmatch(path.removeprefix(MIGRATIONS))
    }


def validate(root, head, previous=None):
    """Validate upstream ancestry, delta inventory, and published migrations.

    A previous product revision, when supplied by CI, freezes all its product
    migrations. The original legacy migration files are always frozen against
    the original product revision, including the first adoption of this guard.
    """
    head = commit(root, head)
    inventory = json.loads(git(root, "show", f"{head}:{INVENTORY}"))
    upstream = commit(root, inventory["upstream"])
    origin = commit(root, inventory["product_origin"])
    revisions = [origin, upstream]
    if previous and previous != "0" * 40:
        revisions.append(commit(root, previous))
    for revision in revisions:
        git(root, "merge-base", "--is-ancestor", revision, head)

    actual = delta(root, upstream, head)
    expected = inventory["paths"]
    errors = []
    for path in sorted(set(actual) | set(expected)):
        if actual.get(path) != expected.get(path):
            errors.append(
                f"inventory mismatch: {path}: expected {expected.get(path)!r}, "
                f"actual {actual.get(path)!r}"
            )
    for path, status in actual.items():
        if not path.startswith(MIGRATIONS) or not path.endswith(".sql"):
            continue
        name = path.removeprefix(MIGRATIONS)
        if status != "A":
            errors.append(f"upstream migration changed: {path}")
        elif name not in LEGACY and not NEW_MIGRATION.fullmatch(name):
            errors.append(f"new product migration must use NNN_gettok_<name>.sql: {path}")

    for revision in [origin] + revisions[2:]:
        frozen = product_migrations(root, revision)
        changed = delta(root, revision, head)
        for path in sorted(frozen):
            if path in changed:
                errors.append(f"published product migration changed: {path}")
    original_migrations = product_migrations(root, origin)
    for name in LEGACY:
        if MIGRATIONS + name not in original_migrations:
            errors.append(f"missing original migration: {name}")

    if errors:
        raise ValueError("\n".join(errors))
    return actual


def main():
    """Check a committed candidate and print a concise boundary report."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--previous", help="exact previous product commit")
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    try:
        head = git(root, "rev-parse", "--verify", args.head + "^{commit}").decode().strip()
        paths = validate(root, head, args.previous)
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        print(f"GetTok fork check failed: {error}", file=sys.stderr)
        return 1
    additions = sum(status == "A" for status in paths.values())
    print(f"GetTok delta: {len(paths)} paths; {additions} new, {len(paths) - additions} shared")
    return 0


if __name__ == "__main__":
    sys.exit(main())
