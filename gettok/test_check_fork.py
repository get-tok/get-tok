"""test_check_fork.py exercises the boundary guard with committed Git fixtures.

Each test owns a temporary repository containing an upstream commit and a
descendant product origin with the three published Identity migrations.
Candidate changes are committed before validation, so these cases use the same
Git object reads as the command-line checker. The unittest cleanup stack
removes each repository after its assertions or setup failures.

Negative cases update selected inputs independently to distinguish ancestry,
inventory, naming, and published-history failures. Some fixtures deliberately
reconcile the inventory after modifying SQL; those cases ensure a reviewed path
list cannot conceal a changed published migration. An unrelated upstream commit
separately checks that matching path metadata cannot establish ancestry.
"""
import json
import subprocess
import tempfile
import unittest
from pathlib import Path

from check_fork import INVENTORY, LEGACY, MIGRATIONS, delta, validate


class ForkGuardTests(unittest.TestCase):
    """ForkGuardTests owns isolated repositories for ancestry and migration
    assertions.
    """

    def setUp(self):
        """setUp creates the committed upstream and product histories for one
        test.

        Cleanup is registered before Git initialization so setup failures also
        release the temporary directory. All later helper methods operate on
        this fixture's repository and use its local author configuration.
        """
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.git("init", "-q")
        self.git("config", "user.name", "Fixture")
        self.git("config", "user.email", "fixture@example.test")
        self.write("core.go", "upstream\n")
        self.write(MIGRATIONS + "316_base.sql", "SELECT 1;\n")
        self.upstream = self.save("upstream")
        for name in LEGACY:
            self.write(MIGRATIONS + name, "SELECT 2;\n")
        self.origin = self.save("product origin")

    def git(self, *args):
        """git returns stripped command output from the current fixture
        repository.
        """
        return subprocess.check_output(["git", "-C", str(self.root), *args]).decode().strip()

    def write(self, name, content):
        """write replaces a fixture file with the supplied UTF-8 text.

        Callers provide repository-relative names and may overwrite an existing
        tracked file. Missing parent directories are created, while committing
        the resulting change remains the caller's next explicit operation.
        """
        file = self.root / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(content, encoding="utf-8")

    def save(self, message):
        """save commits all current fixture changes and returns the complete
        SHA.

        The repository belongs to one test, so staging every added, modified,
        and deleted path is intentional. Git failures propagate to the test
        instead of returning an identifier for uncommitted content.
        """
        self.git("add", "-A")
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")

    def inventory(self, head, upstream=None):
        """inventory commits a boundary record for the fixture's candidate
        state.

        Path statuses are measured against the fixture's actual upstream and
        include the new inventory path before that file is committed. The
        product-origin field always retains the original fixture commit, so
        later SQL edits cannot replace the frozen historical reference.

        The optional upstream argument changes only the recorded ancestry
        anchor. This lets the unrelated-upstream case isolate ancestry
        rejection while retaining the candidate's measured path inventory; it
        does not silently recalculate that inventory against the unrelated
        branch.
        """
        anchor = upstream or self.upstream
        paths = delta(self.root, self.upstream, head)
        paths[INVENTORY] = "A"
        self.write(INVENTORY, json.dumps({
            "upstream": anchor, "product_origin": self.origin, "paths": paths,
        }))
        return self.save("review inventory")

    def test_accepts_exact_delta(self):
        """test_accepts_exact_delta accepts an added adapter and a reviewed
        shared edit.

        The returned status must retain the shared modification, confirming
        that validation reports the committed candidate's reviewed delta.
        """
        self.write("gettok/adapter.go", "adapter\n")
        self.write("core.go", "upstream + integration\n")
        head = self.inventory(self.save("isolated adapter"))
        self.assertEqual(validate(self.root, head)["core.go"], "M")

    def test_rejects_unreviewed_shared_deletion_and_new_file(self):
        """test_rejects_unreviewed_shared_deletion_and_new_file rejects
        unlisted changes.

        Validation must reject the removed shared path even though the
        candidate still descends from the previously reviewed commit.
        """
        head = self.inventory(self.origin)
        (self.root / "core.go").unlink()
        self.write("unexpected.go", "unreviewed\n")
        changed = self.save("unreviewed paths")
        with self.assertRaisesRegex(ValueError, "inventory mismatch: core.go"):
            validate(self.root, changed, head)

    def test_rejects_published_migration_edit_even_if_inventory_matches(self):
        """test_rejects_published_migration_edit_even_if_inventory_matches
        freezes SQL.

        Validation must still reject the original migration's changed content,
        demonstrating that path approval cannot replace the product-history
        check.
        """
        self.write(MIGRATIONS + LEGACY[0], "SELECT 3;\n")
        head = self.inventory(self.save("edit historical SQL"))
        with self.assertRaisesRegex(ValueError, "published product migration changed"):
            validate(self.root, head)

    def test_rejects_upstream_migration_edit(self):
        """test_rejects_upstream_migration_edit rejects changed SQL despite its
        inventory.

        Validation must reject the shared migration modification because
        upstream history remains immutable independently of the product's
        inventory contents.
        """
        self.write(MIGRATIONS + "316_base.sql", "SELECT 4;\n")
        head = self.inventory(self.save("edit upstream SQL"))
        with self.assertRaisesRegex(ValueError, "upstream migration changed"):
            validate(self.root, head)

    def test_rejects_unqualified_new_migration_name(self):
        """test_rejects_unqualified_new_migration_name rejects a missing GetTok
        marker.

        Validation must reject the committed SQL despite its reviewed inventory
        entry, preserving the distinction between future product and upstream
        files.
        """
        self.write(MIGRATIONS + "321_extra.sql", "SELECT 5;\n")
        head = self.inventory(self.save("new SQL"))
        with self.assertRaisesRegex(ValueError, "must use NNN_gettok"):
            validate(self.root, head)

    def test_freezes_new_product_migration_after_publication(self):
        """test_freezes_new_product_migration_after_publication checks later
        SQL edits.

        Supplying the accepted revision as previous must freeze that file and
        reject its rewritten SQL on the next validation.
        """
        name = MIGRATIONS + "321_gettok_example.sql"
        self.write(name, "SELECT 5;\n")
        previous = self.inventory(self.save("new named SQL"))
        validate(self.root, previous)
        self.write(name, "SELECT 6;\n")
        changed = self.save("changed published SQL")
        with self.assertRaisesRegex(ValueError, "published product migration changed"):
            validate(self.root, changed, previous)

    def test_rejects_stale_inventory_entries(self):
        """test_rejects_stale_inventory_entries rejects a record for a removed
        file.

        Validation must reject the stale record, preventing the reviewed
        boundary list from silently describing paths absent from the candidate.
        """
        self.write("gettok/old.txt", "old\n")
        head = self.inventory(self.save("new product file"))
        (self.root / "gettok/old.txt").unlink()
        changed = self.save("remove product file")
        with self.assertRaisesRegex(ValueError, "inventory mismatch: gettok/old.txt"):
            validate(self.root, changed, head)

    def test_rejects_unrelated_upstream(self):
        """test_rejects_unrelated_upstream checks an anchor outside the product
        ancestry.

        Validation must propagate Git's ancestry failure even though the
        product origin and measured candidate path statuses remain otherwise
        available.
        """
        self.git("checkout", "-q", "--detach", self.upstream)
        self.write("other.go", "unrelated\n")
        unrelated = self.save("unrelated upstream")
        self.git("checkout", "-q", "--detach", self.origin)
        head = self.inventory(self.origin, unrelated)
        with self.assertRaises(subprocess.CalledProcessError):
            validate(self.root, head)


if __name__ == "__main__":
    unittest.main()
