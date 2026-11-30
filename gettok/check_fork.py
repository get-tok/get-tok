"""check_fork.py verifies the committed GetTok boundary and migration history.

The checker reads a pinned upstream ancestor, product origin, and path
inventory from the candidate commit. It compares committed Git objects so
uncommitted files cannot change the result. A full checkout must already
contain every referenced commit; the checker never fetches a remote or changes
the checkout.

An exact path inventory does not establish semantic correctness. The checker
also requires upstream and product ancestry, preserves the original Identity
migration names and bytes, and freezes later product migrations when CI
supplies the previous published revision. These independent constraints prevent
an inventory edit from authorizing a rewrite of a published SQL history.
"""
import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

# INVENTORY and MIGRATIONS locate the reviewed boundary record and SQL files
# inside committed trees; working-tree edits do not supply either input.
INVENTORY = "gettok/fork-boundary.json"
MIGRATIONS = "backend/migrations/"
# SHA restricts metadata references to full lowercase object IDs, preventing
# moving branch names or abbreviated identifiers from selecting the baseline.
SHA = re.compile(r"[0-9a-f]{40}")
# NEW_MIGRATION identifies future product SQL by its complete GetTok filename;
# upstream files with the same numeric prefix remain separate migration records.
NEW_MIGRATION = re.compile(r"[0-9]{3}_gettok_[a-z0-9]+(?:_[a-z0-9]+)*\.sql")
# LEGACY names the three already published Identity migrations whose exact
# contents remain frozen against the original product revision on every check.
LEGACY = (
    "317_central_identity_sessions.sql",
    "318_central_identity_closures.sql",
    "319_central_identity_lifecycle_inbox.sql",
)


def git(root, *args):
    """git reads the caller's repository and returns Git output."""
    return subprocess.check_output(["git", "-C", str(root), *args])


def commit(root, value):
    """commit resolves a full lowercase identifier to the same commit object.

    Callers must provide an object already present in the checkout. Invalid
    identifiers raise ValueError, while unavailable objects retain Git's
    command failure so the CLI rejects an incomplete local history.
    """
    if not isinstance(value, str) or not SHA.fullmatch(value):
        raise ValueError(f"invalid commit SHA: {value!r}")
    actual = git(root, "rev-parse", "--verify", value + "^{commit}").decode().strip()
    if actual != value:
        raise ValueError(f"not a commit: {value}")
    return actual


def delta(root, base, head):
    """delta returns exact path statuses between two committed revisions.

    Rename detection stays disabled so removing an old path and adding a new
    path remain separately reviewable. Malformed status/path pairs raise
    ValueError instead of silently dropping an incomplete record.
    """
    raw = git(root, "diff", "--name-status", "--no-renames", "-z", base, head, "--")
    if not raw:
        return {}
    fields = raw.decode("utf-8").rstrip("\0").split("\0")
    if len(fields) % 2:
        raise ValueError("unexpected git diff record")
    return {path: status for status, path in zip(fields[::2], fields[1::2])}


def product_migrations(root, ref):
    """product_migrations selects the committed product-owned SQL paths.

    Selection uses the three exact legacy filenames and the future GetTok
    filename convention. The full path remains the identity even when an
    upstream migration shares its numeric prefix.
    """
    names = git(root, "ls-tree", "-r", "--name-only", "-z", ref, "--", MIGRATIONS)
    return {
        path for path in names.decode().split("\0")
        if path.removeprefix(MIGRATIONS) in LEGACY
        or NEW_MIGRATION.fullmatch(path.removeprefix(MIGRATIONS))
    }


def validate(root, head, previous=None):
    """validate checks ancestry, path inventory, and migration immutability.

    The candidate's committed inventory supplies both immutable baseline
    identifiers. Each baseline must be an ancestor of the candidate, and every
    path status must match the inventory. A missing local Git object fails the
    check; validation never fetches or repairs the checkout.

    The original product revision always freezes the three published Identity
    migrations. A nonzero previous revision supplied by CI also freezes its
    product migrations and must remain an ancestor. An inventory update cannot
    authorize changing these files or upstream SQL; collected violations raise
    ValueError after all path and migration comparisons have run.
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
    """main checks a candidate and returns the command-line exit status.

    The default candidate is HEAD; --previous adds the last published product
    revision to the ancestry and migration checks. Validation or Git failures
    return one after a diagnostic, and successful checks report path counts.
    """
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--previous", help="exact previous product commit")
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    try:
        head = git(root, "rev-parse", "--verify", args.head + "^{commit}").decode().strip()
        paths = validate(root, head, args.previous)
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        # Keep validation and Git read failures visible to CI through a nonzero
        # exit status; no partial inventory count is reported as a successful check.
        print(f"GetTok fork check failed: {error}", file=sys.stderr)
        return 1
    additions = sum(status == "A" for status in paths.values())
    print(f"GetTok delta: {len(paths)} paths; {additions} new, {len(paths) - additions} shared")
    return 0


if __name__ == "__main__":
    sys.exit(main())
