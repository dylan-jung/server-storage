#!/usr/bin/env bash
# Release a version: scripts/release.sh 1.2.3
#
# Run it on this server, in this checkout, on `dev`. If it stops, fix what it
# names and run it again: steps already done are skipped. It never moves or
# re-creates a tag; a release that needs a code fix is a new PATCH version.
set -euo pipefail
cd "$(dirname "$0")/.."

version="${1:?usage: scripts/release.sh X.Y.Z}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "a version looks like 1.2.3" >&2; exit 2; }
tag="v$version"
site="${DEPLOY_URL:-https://cabinet.dylearning.com}"
repo="$(git remote get-url origin | sed -E 's#.*github\.com[:/]##; s#\.git$##')"
stop() { echo "stopped: $*" >&2; exit 1; }

[ "$(git branch --show-current)" = dev ] || stop "releases are cut from dev; check it out first"
[ -z "$(git status --porcelain)" ] || stop "the working tree has changes"
git fetch -q origin --tags
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/dev)" ] || stop "dev differs from origin/dev; pull or push first"

if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  echo "1-3. $tag exists already"
  [ "$(git rev-parse "$tag^{commit}")" = "$(git rev-parse HEAD)" ] ||
    stop "$tag is not the commit checked out; a tag is never moved, release a new version"
else
  # 1. dev must say the version being released.
  if [ "$(scripts/set-version.sh)" != "$version" ]; then
    scripts/set-version.sh "$version"
    git commit -q -am "Set the version to $version"
    git push -q origin dev
    stop "dev now says $version and was pushed; run this again when CI has passed"
  fi
  echo "1. dev says $version"

  # 2. Only a commit CI has passed is released.
  sha="$(git rev-parse HEAD)"
  runs="$(curl -fsS "https://api.github.com/repos/$repo/commits/$sha/check-runs")" || stop "could not ask GitHub about CI"
  echo "$runs" | python3 -c '
import json, sys
runs = json.load(sys.stdin).get("check_runs", [])
bad = [r["name"] for r in runs if r["status"] != "completed" or r["conclusion"] != "success"]
sys.exit(0 if runs and not bad else 1)' || stop "CI has not passed for $sha yet"
  echo "2. CI passed for ${sha:0:7}"

  # 3. main moves forward to dev, never otherwise; then the tag.
  git push -q origin dev:main
  git tag -a "$tag" -m "$version" dev
  git push -q origin "$tag"
  echo "3. main is at dev and $tag is pushed"
fi

# 4. Build and start exactly the tagged commit.
docker compose up -d --build
echo "4. built and started $tag"

# 5. What answers must be that version.
for _ in $(seq 1 30); do
  live="$(curl -fsS "$site/healthz" 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("version",""))' 2>/dev/null || true)"
  [ "$live" = "$version" ] && break
  sleep 2
done
[ "$live" = "$version" ] || stop "$site answers version '${live:-nothing}', not $version"
echo "5. $site runs $version"

# 6. Release notes are the commit subjects since the last release.
prev="$(git describe --tags --abbrev=0 "$tag^" 2>/dev/null || true)"
notes="$(git log --no-merges --format='- %s' ${prev:+$prev..}"$tag" | grep -v -E '^- (Set the version to|Start work on) ' || true)"
echo "6. changes in $tag:"; echo "$notes"
if command -v gh >/dev/null; then
  gh release view "$tag" >/dev/null 2>&1 || gh release create "$tag" --title "$tag" --notes "$notes"
  echo "   GitHub release is up"
else
  echo "   (gh is not installed here: no GitHub release was made)"
fi

echo "done. Next on dev: scripts/set-version.sh <next> and commit it as \"Start work on <next>\"."
