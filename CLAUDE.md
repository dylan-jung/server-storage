# cabinet

A self-hosted file store (Go server, React app, Python client). `README.md`
describes what it does and its HTTP surface; `docs/brand.md` the name and
mark; `docs/integration-interface.md` what is decided about connected
services. Layering is enforced by `internal/archtest`.

## Branches and versions

The same rules as paper-room, adapted to a server.

```
feat/… ─┐  (PR, squash)
fix/…  ─┼──────────────▶ dev ──(fast-forward)──▶ main ─▶ vX.Y.Z tag
chore/…─┘
         hotfix/… ──(PR, squash)──▶ main (then merge main into dev)
```

- Work happens on `feat/`, `fix/` or `chore/` branches cut from `dev` and
  reaches `dev` by a squashed pull request; its title becomes the commit
  subject. Nothing is committed straight to `dev` or `main` except the
  version commits the release makes.
- `main` holds released versions only. It moves by fast-forward to `dev` at
  a release, and its tip always carries a tag.
- Versions are MAJOR.MINOR.PATCH. A new feature raises MINOR, bug fixes
  alone raise PATCH, small UI polish is a PATCH. MAJOR is for a change after
  which existing data or existing clients no longer work as they are. The
  version written on `dev` in advance is decided again at release from what
  actually went in. When unsure, propose the lower one and ask.
- The version is written in `VERSION` (built into the server, reported by
  `/healthz`), the Python client (`pyproject.toml`, `cabinet.py`) and its
  copy in the skill. `scripts/set-version.sh X.Y.Z` changes them together;
  with no argument it checks they agree, and CI runs that check.
- Tags are annotated `vX.Y.Z`, made only at a release, and never moved or
  re-created. A release that needs a code fix is released again as the next
  PATCH.
- **Merging a pull request, tagging and releasing happen only when the user
  says so.** So does deploying: production runs released versions.

## Release

`scripts/release.sh X.Y.Z`, run on this server in this checkout on `dev`. If
it stops, fix what it names and run it again; finished steps are skipped.

1. `dev` must say the version; if not, the script sets it, commits
   ("Set the version to X.Y.Z"), pushes and stops until CI has run.
2. CI must have passed for that commit.
3. `main` is fast-forwarded to `dev`; the tag is made and pushed.
4. The tagged commit is built and started (`docker compose up -d --build`).
5. `https://cabinet.dylearning.com/healthz` must answer that version.
6. Release notes are the commit subjects since the previous tag; a GitHub
   release is made when `gh` is available.

Afterwards write the next version on `dev` (`scripts/set-version.sh`, commit
"Start work on X.Y.Z").

## Checks

`go vet ./... && go test ./...` and `cd web && npm run build` before any
pull request. There is no Go on this host: run it through Docker (see the
memory note on the build environment). A change to the UI is looked at in a
browser against a server started on another port with a temporary data
folder, never against production data.
