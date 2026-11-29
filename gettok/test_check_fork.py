"""Exercise the fork guard against committed trees in real temporary Git repos."""
import json
import subprocess
import tempfile
import unittest
from pathlib import Path

from check_fork import INVENTORY, LEGACY, MIGRATIONS, delta, validate


class ForkGuardTests(unittest.TestCase):
    """Each fixture has a real upstream, product origin, and merge ancestry."""

    def setUp(self):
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
        return subprocess.check_output(["git", "-C", str(self.root), *args]).decode().strip()

    def write(self, name, content):
        file = self.root / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(content, encoding="utf-8")

    def save(self, message):
        self.git("add", "-A")
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")

    def inventory(self, head, upstream=None):
        anchor = upstream or self.upstream
        paths = delta(self.root, self.upstream, head)
        paths[INVENTORY] = "A"
        self.write(INVENTORY, json.dumps({
            "upstream": anchor, "product_origin": self.origin, "paths": paths,
        }))
        return self.save("review inventory")

    def test_accepts_exact_delta(self):
        self.write("gettok/adapter.go", "adapter\n")
        self.write("core.go", "upstream + integration\n")
        head = self.inventory(self.save("isolated adapter"))
        self.assertEqual(validate(self.root, head)["core.go"], "M")

    def test_rejects_unreviewed_shared_deletion_and_new_file(self):
        head = self.inventory(self.origin)
        (self.root / "core.go").unlink()
        self.write("unexpected.go", "unreviewed\n")
        changed = self.save("unreviewed paths")
        with self.assertRaisesRegex(ValueError, "inventory mismatch: core.go"):
            validate(self.root, changed, head)

    def test_rejects_published_migration_edit_even_if_inventory_matches(self):
        self.write(MIGRATIONS + LEGACY[0], "SELECT 3;\n")
        head = self.inventory(self.save("edit historical SQL"))
        with self.assertRaisesRegex(ValueError, "published product migration changed"):
            validate(self.root, head)

    def test_rejects_upstream_migration_edit(self):
        self.write(MIGRATIONS + "316_base.sql", "SELECT 4;\n")
        head = self.inventory(self.save("edit upstream SQL"))
        with self.assertRaisesRegex(ValueError, "upstream migration changed"):
            validate(self.root, head)

    def test_rejects_unqualified_new_migration_name(self):
        self.write(MIGRATIONS + "321_extra.sql", "SELECT 5;\n")
        head = self.inventory(self.save("new SQL"))
        with self.assertRaisesRegex(ValueError, "must use NNN_gettok"):
            validate(self.root, head)

    def test_freezes_new_product_migration_after_publication(self):
        name = MIGRATIONS + "321_gettok_example.sql"
        self.write(name, "SELECT 5;\n")
        previous = self.inventory(self.save("new named SQL"))
        validate(self.root, previous)
        self.write(name, "SELECT 6;\n")
        changed = self.save("changed published SQL")
        with self.assertRaisesRegex(ValueError, "published product migration changed"):
            validate(self.root, changed, previous)

    def test_rejects_stale_inventory_entries(self):
        self.write("gettok/old.txt", "old\n")
        head = self.inventory(self.save("new product file"))
        (self.root / "gettok/old.txt").unlink()
        changed = self.save("remove product file")
        with self.assertRaisesRegex(ValueError, "inventory mismatch: gettok/old.txt"):
            validate(self.root, changed, head)

    def test_rejects_unrelated_upstream(self):
        self.git("checkout", "-q", "--detach", self.upstream)
        self.write("other.go", "unrelated\n")
        unrelated = self.save("unrelated upstream")
        self.git("checkout", "-q", "--detach", self.origin)
        head = self.inventory(self.origin, unrelated)
        with self.assertRaises(subprocess.CalledProcessError):
            validate(self.root, head)


if __name__ == "__main__":
    unittest.main()
