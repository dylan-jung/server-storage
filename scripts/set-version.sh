#!/usr/bin/env bash
# Set the version everywhere it is written, or with no argument check that
# every place agrees. The places: VERSION (the server reads it at build
# time), the Python client's package and module, and its copy in the skill.
set -euo pipefail
cd "$(dirname "$0")/.."

places() {
  cat VERSION
  python3 - <<'PY'
import re
print(re.search(r'^version = "(.+)"$', open("sdk/python/pyproject.toml").read(), re.M).group(1))
for p in ("sdk/python/cabinet.py", "skills/cabinet/scripts/cabinet.py"):
    print(re.search(r'^__version__ = "(.+)"$', open(p).read(), re.M).group(1))
PY
}

if [ $# -eq 0 ]; then
  if [ "$(places | sort -u | wc -l)" -ne 1 ]; then
    echo "the version is not the same everywhere:" >&2
    places | sort | uniq -c >&2
    exit 1
  fi
  cat VERSION
  exit 0
fi

version="$1"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "a version looks like 1.2.3, not '$version'" >&2; exit 2; }
echo "$version" > VERSION
VERSION="$version" python3 - <<'PY'
import os, re
v = os.environ["VERSION"]
def edit(path, fn):
    s = open(path).read()
    open(path, "w").write(fn(s))
edit("sdk/python/pyproject.toml", lambda s: re.sub(r'^version = ".+"$', 'version = "%s"' % v, s, count=1, flags=re.M))
for p in ("sdk/python/cabinet.py", "skills/cabinet/scripts/cabinet.py"):
    edit(p, lambda s: re.sub(r'^__version__ = ".+"$', '__version__ = "%s"' % v, s, count=1, flags=re.M))
PY
"$0" >/dev/null && echo "version is now $version"
