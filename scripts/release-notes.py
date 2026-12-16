"""Print one dated CHANGELOG.md entry for a GitHub Release."""

import os
from pathlib import Path
import re
import sys


def release_notes(changelog, tag):
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag):
        raise SystemExit(f"Expected a vX.Y.Z tag, got {tag!r}")

    sections = re.split(r"^## ", changelog, flags=re.MULTILINE)[1:]
    matches = [section for section in sections if re.match(rf"{re.escape(tag)}(\s|$)", section)]
    if len(matches) != 1:
        raise SystemExit(f"Expected exactly one CHANGELOG.md entry for {tag}")
    heading, _, body = matches[0].partition("\n")
    if not re.fullmatch(rf"{re.escape(tag)} \(\d{{4}}-\d{{2}}-\d{{2}}\)", heading):
        raise SystemExit(f"Date the {tag} entry as YYYY-MM-DD before tagging")
    if not body.strip():
        raise SystemExit(f"Empty CHANGELOG.md entry for {tag}")

    # Relative links in a release should open files from the tagged tree.
    server = os.environ.get("GITHUB_SERVER_URL", "https://github.com")
    repo = os.environ.get("GITHUB_REPOSITORY", "NimbleTerminal/ntmaps")

    def link(match):
        path = match.group(1)
        kind = "tree" if path.endswith("/") else "blob"
        return f"]({server}/{repo}/{kind}/{tag}/{path})"

    return re.sub(r"\]\(([\w.-]+/[^)]+)\)", link, body.strip())


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("Usage: python3 scripts/release-notes.py vX.Y.Z")
    print(release_notes(Path("CHANGELOG.md").read_text(encoding="utf-8"), sys.argv[1]))
