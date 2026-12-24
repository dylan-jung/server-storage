"""Client for a server-storage instance: upload and download files and whole
folders by path.

One file, standard library only. Use it as a module::

    from server_storage import Storage
    s = Storage()                      # reads STORAGE_URL and STORAGE_TOKEN
    s.upload("./report", "projects/report")     # a folder, recursively
    s.download("projects/report", "./copy")
    print(s.share("projects/report", expires_in_hours=24))

or from a shell::

    python server_storage.py put ./report projects/report
    python server_storage.py get projects/report ./copy
    python server_storage.py ls projects
    python server_storage.py publish ./out --to vision/aug-sweep/run-7 --title "Aug sweep"

``publish`` is for finished results: it uploads a folder (or one file) and
freezes it into a bundle, a copy that never changes, and prints the bundle's
address. Anyone with that address can read it; it does not expire.

The address and token come from the arguments, else from the environment
(``STORAGE_URL``, ``STORAGE_TOKEN``), else from the file ``login`` writes:
``~/.config/server-storage/config.json``.

Remote paths are relative to the top of the library, with "/" between names;
"" is the top itself. A remote path always names the thing itself, never the
folder to put it into: ``upload("a.txt", "docs/a.txt")``, not ``"docs/"``.
"""

from __future__ import annotations

import argparse
import getpass
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any, Iterator

__all__ = ["Storage", "StorageError", "fetch", "MANIFEST", "MANIFEST_SCHEMA", "CONFIG_PATH"]
__version__ = "0.3.0"

MANIFEST = "manifest.json"
MANIFEST_SCHEMA = "labbook-artifact/1"
CONFIG_PATH = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "server-storage" / "config.json"

_CHUNK = 1024 * 1024


class StorageError(Exception):
    """The server refused a request. ``status`` is the HTTP status and ``code``
    a stable word such as ``not_found``, ``conflict`` or ``quota_exceeded``."""

    def __init__(self, status: int, code: str, message: str):
        super().__init__(f"{message} ({status} {code})")
        self.status, self.code, self.message = status, code, message


def _clean(remote: str) -> list[str]:
    parts = [p for p in str(remote).replace("\\", "/").split("/") if p]
    if any(p in (".", "..") for p in parts):
        raise ValueError(f"remote path may not contain '.' or '..': {remote!r}")
    return parts


def _sha256(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(_CHUNK):
            h.update(chunk)
    return h.hexdigest()


def _config() -> dict:
    try:
        return json.loads(CONFIG_PATH.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}


def _git(*args: str) -> str:
    try:
        out = subprocess.run(["git", *args], capture_output=True, text=True, timeout=10)
        return out.stdout.strip() if out.returncode == 0 else ""
    except (OSError, subprocess.SubprocessError):
        return ""


def _without_credentials(remote: str) -> str:
    """A git remote may carry a password or token (https://user:token@host/…);
    a manifest is readable by anyone with the link, so it must not."""
    parts = urllib.parse.urlsplit(remote)
    if parts.scheme in ("http", "https") and "@" in parts.netloc:
        return urllib.parse.urlunsplit(parts._replace(netloc=parts.netloc.rsplit("@", 1)[1]))
    return remote


def _raw(link: str, rel: str) -> str:
    return link.rstrip("/") + "/raw/" + "/".join(urllib.parse.quote(p, safe="") for p in _clean(rel))


class Storage:
    """A connection to one server. Safe to share between threads."""

    def __init__(self, url: str | None = None, token: str | None = None, *, timeout: float = 60):
        saved = _config()
        url = url or os.environ.get("STORAGE_URL") or saved.get("url")
        token = token or os.environ.get("STORAGE_TOKEN") or saved.get("token")
        if not url:
            raise ValueError("no server address: pass url=, set STORAGE_URL, or run the login command")
        if not token:
            raise ValueError("no API token: pass token=, set STORAGE_TOKEN, or run the login command")
        self.url = url.rstrip("/")
        self._token = token
        self.timeout = timeout

    # ---- plumbing ----

    def _fs(self, remote: str, query: str = "") -> str:
        path = "/".join(urllib.parse.quote(p, safe="") for p in _clean(remote))
        return f"{self.url}/api/fs/{path}" + (f"?{query}" if query else "")

    def _open(self, method: str, url: str, body: Any = None, headers: dict[str, str] | None = None):
        req = urllib.request.Request(url, data=body, method=method)
        req.add_header("Authorization", f"Bearer {self._token}")
        req.add_header("User-Agent", f"server-storage-python/{__version__}")
        for k, v in (headers or {}).items():
            req.add_header(k, v)
        try:
            return urllib.request.urlopen(req, timeout=self.timeout)
        except urllib.error.HTTPError as e:
            raw = e.read()
            try:
                info = json.loads(raw)
                code, message = info.get("code", "error"), info.get("error", "")
            except ValueError:
                code, message = "error", raw.decode("utf-8", "replace")[:200]
            if e.code == 404:
                # The server answers "not found" for a bad token too, so as not
                # to reveal what exists. Say so, or the error misleads.
                message = (message or "not found") + "; check the path and the token"
            raise StorageError(e.code, code, message or e.reason) from None

    def _json(self, method: str, url: str, payload: Any = None) -> Any:
        body = headers = None
        if payload is not None:
            body, headers = json.dumps(payload).encode(), {"Content-Type": "application/json"}
        with self._open(method, url, body, headers) as res:
            raw = res.read()
        return json.loads(raw) if raw else None

    # ---- looking ----

    def stat(self, remote: str) -> dict:
        """Facts about one file or folder: name, kind, size, sha256, updatedAt…"""
        return self._json("GET", self._fs(remote, "stat"))["node"]

    def exists(self, remote: str) -> bool:
        try:
            self.stat(remote)
            return True
        except StorageError as e:
            if e.status == 404:
                return False
            raise

    def list(self, remote: str = "") -> list[dict]:
        """What is directly inside a folder."""
        info = self._json("GET", self._fs(remote, "stat"))
        if info["node"]["kind"] != "folder":
            raise NotADirectoryError(remote)
        return info.get("children") or []

    def walk(self, remote: str = "") -> Iterator[tuple[str, dict]]:
        """Every file and folder below a folder, as (path relative to it, facts)."""
        for child in self.list(remote):
            yield child["name"], child
            if child["kind"] == "folder":
                for sub, node in self.walk(f"{remote}/{child['name']}"):
                    yield f"{child['name']}/{sub}", node

    def usage(self) -> dict:
        """Bytes and files stored, and the quota (0 means unlimited)."""
        return self._json("GET", f"{self.url}/api/usage")

    # ---- changing ----

    def mkdir(self, remote: str) -> dict:
        """Make a folder and any missing parents. Fine if it already exists."""
        return self._json("POST", self._fs(remote))["node"]

    def delete(self, remote: str) -> None:
        """Move a file or folder to the trash (the owner can restore it)."""
        with self._open("DELETE", self._fs(remote)):
            pass

    def write_bytes(self, remote: str, data: bytes, *, conflict: str = "replace") -> dict:
        return self._json_put(remote, data, len(data), conflict)

    def write_text(self, remote: str, text: str, *, conflict: str = "replace") -> dict:
        return self.write_bytes(remote, text.encode("utf-8"), conflict=conflict)

    def read_bytes(self, remote: str) -> bytes:
        with self._open("GET", self._fs(remote)) as res:
            return res.read()

    def read_text(self, remote: str) -> str:
        return self.read_bytes(remote).decode("utf-8")

    def _json_put(self, remote: str, body: Any, length: int, conflict: str) -> dict:
        if not _clean(remote):
            raise ValueError("the remote path needs a file name")
        headers = {"Content-Length": str(length), "Content-Type": "application/octet-stream"}
        with self._open("PUT", self._fs(remote, f"conflict={conflict}"), body, headers) as res:
            return json.loads(res.read())

    def upload(self, local: str | os.PathLike, remote: str, *, conflict: str = "replace",
               skip_unchanged: bool = True, workers: int = 4) -> list[dict]:
        """Upload a file, or a folder with everything in it.

        ``remote`` is the path the file or folder will have. Missing folders are
        made. ``conflict`` says what happens to a file already there: "replace"
        (default), "rename" (keep both) or "error". With ``skip_unchanged`` a
        file whose content is already there is left alone, so repeating an
        upload is cheap. Returns facts about each file sent, in no fixed order.
        """
        src = Path(local)
        if src.is_file():
            return [self._put_file(src, remote, conflict)]
        if not src.is_dir():
            raise FileNotFoundError(f"no such local file or folder: {local}")

        jobs: list[tuple[Path, str]] = []
        empty: list[str] = []
        for root, dirs, files in os.walk(src):  # does not follow symlinked folders
            rel = Path(root).relative_to(src).as_posix()
            base = remote if rel == "." else f"{remote}/{rel}"
            if not dirs and not files:
                empty.append(base)
            for name in files:
                path = Path(root, name)
                if path.is_file() and not path.is_symlink():
                    jobs.append((path, f"{base}/{name}"))

        known: dict[str, str] = {}
        if skip_unchanged and conflict == "replace" and self.exists(remote):
            known = {p: n.get("sha256", "") for p, n in self.walk(remote) if n["kind"] == "file"}

        def send(job: tuple[Path, str]) -> dict | None:
            path, dest = job
            rel = dest[len(remote):].lstrip("/")
            if rel in known and known[rel] == _sha256(path):
                return None
            return self._put_file(path, dest, conflict)

        self.mkdir(remote)
        for folder in empty:
            self.mkdir(folder)
        with ThreadPoolExecutor(max_workers=max(1, workers)) as pool:
            return [node for node in pool.map(send, jobs) if node is not None]

    def _put_file(self, path: Path, remote: str, conflict: str) -> dict:
        with open(path, "rb") as f:
            return self._json_put(remote, f, path.stat().st_size, conflict)

    def download(self, remote: str, local: str | os.PathLike, *, workers: int = 4) -> list[Path]:
        """Download a file, or a folder with everything in it, to ``local``:
        the path the file or folder will have here. Returns the files written."""
        dest = Path(local)
        if self.stat(remote)["kind"] == "file":
            return [self._get_file(remote, dest)]
        dest.mkdir(parents=True, exist_ok=True)
        jobs = []
        for rel, node in self.walk(remote):
            if node["kind"] == "folder":
                (dest / rel).mkdir(parents=True, exist_ok=True)
            else:
                jobs.append((f"{remote}/{rel}", dest / rel))
        with ThreadPoolExecutor(max_workers=max(1, workers)) as pool:
            return list(pool.map(lambda job: self._get_file(*job), jobs))

    def download_zip(self, remote: str, local_zip: str | os.PathLike) -> Path:
        """Download a folder as one zip file, built by the server."""
        return self._get_file(remote, Path(local_zip), "zip")

    def _get_file(self, remote: str, dest: Path, query: str = "") -> Path:
        dest.parent.mkdir(parents=True, exist_ok=True)
        # Write beside the target and rename, so a failed download never
        # leaves a half-written file under the real name.
        fd, tmp = tempfile.mkstemp(dir=dest.parent, prefix=".download-")
        try:
            with os.fdopen(fd, "wb") as out, self._open("GET", self._fs(remote, query)) as res:
                shutil.copyfileobj(res, out, _CHUNK)
            os.replace(tmp, dest)
        except BaseException:
            Path(tmp).unlink(missing_ok=True)
            raise
        return dest

    # ---- finished results ----

    def seal(self, remote: str) -> dict:
        """Make a file or folder final: nothing in it can be added, replaced,
        renamed or removed afterwards. This cannot be undone; only the owner,
        logged in, can still delete it as a whole."""
        return self._json("POST", self._fs(remote, "seal"))["node"]

    def publish(self, local: str | os.PathLike, to: str, *, title: str = "", description: str = "",
                metrics: dict | None = None, params: dict | None = None,
                descriptions: dict[str, str] | None = None, external: list[dict] | None = None,
                command: str = "") -> dict:
        """Upload a folder of results (or one file) to ``to`` and freeze it.

        ``to`` is where the working copy goes, by convention
        ``<project>/<experiment>/<run>``. The server then makes a bundle: a
        copy that never changes, readable by anyone who has its address, with
        no expiry. Returns ``id``, ``url`` (the page people open),
        ``manifestUrl``, ``sha256``, ``createdAt``, ``files`` and ``bytes``.
        Publishing the same content again returns the same bundle.

        What you pass here is written into the folder's ``manifest.json``:
        ``description`` (what was done and found), ``metrics`` and ``params``
        (small dictionaries), ``descriptions`` (file path -> what it shows) and
        ``external`` (a list of ``{"title", "target", "note"}`` for things too
        big to upload, such as checkpoints). A ``manifest.json`` already in the
        folder is the starting point and may carry any further fields. The git
        commit of the current directory is recorded.
        """
        src = Path(local)
        if not src.exists():
            raise FileNotFoundError(f"no such local file or folder: {local}")
        if not _clean(to):
            raise ValueError("publish needs a place to put the results, like project/experiment/run")
        to = "/".join(_clean(to))
        if src.is_file():
            names = {src.name: src}
            title = title or src.name
        else:
            names = {p.relative_to(src).as_posix(): p for p in src.rglob("*") if p.is_file() and not p.is_symlink()}
        manifest: dict = {}
        if MANIFEST in names:
            manifest = json.loads(names.pop(MANIFEST).read_text(encoding="utf-8"))
            if not isinstance(manifest, dict):
                raise ValueError(f"{MANIFEST} must hold a JSON object")
        if not names:
            raise ValueError(f"nothing to publish in {local}")

        for key, value in (("title", title), ("description", description), ("command", command),
                           ("metrics", metrics), ("params", params), ("external", external)):
            if value:
                manifest[key] = value
        if "code" not in manifest and (commit := _git("rev-parse", "HEAD")):
            manifest["code"] = {"repo": _without_credentials(_git("config", "--get", "remote.origin.url")),
                                "commit": commit, "dirty": bool(_git("status", "--porcelain"))}
        entries = {e["path"]: e for e in manifest.get("files", []) if isinstance(e, dict) and "path" in e}
        for path, text in (descriptions or {}).items():
            entries.setdefault(path, {"path": path})["description"] = text
        unknown = sorted(set(entries) - set(names))
        if unknown:
            raise ValueError(f"these described files are not in {local}: {', '.join(unknown)}")
        manifest["files"] = [entries[p] for p in sorted(entries)]

        # Whatever is in the folder becomes part of the bundle, so leftovers
        # from an earlier attempt must not ride along.
        if self.exists(to):
            there = {p for p, n in self.walk(to) if n["kind"] == "file"} - {MANIFEST}
            extra = sorted(there - set(names))
            if extra:
                raise ValueError(f"{to} already holds other files ({', '.join(extra[:5])}"
                                 f"{', …' if len(extra) > 5 else ''}); publish to a new place or remove them")
        if src.is_file():
            self.upload(src, f"{to}/{src.name}")
        else:
            self.upload(src, to)
        self.write_text(f"{to}/{MANIFEST}", json.dumps(manifest, ensure_ascii=False, indent=2) + "\n")
        return self._json("POST", f"{self.url}/api/bundles", {"path": to, "title": title})

    def bundles(self) -> list[dict]:
        """Everything published, newest first."""
        return self._json("GET", f"{self.url}/api/bundles")["bundles"]

    def unpublish(self, bundle: str) -> None:
        """Delete a bundle by id or address. Its address answers "gone" from
        then on, for everyone and every note that links to it."""
        bundle_id = bundle.rstrip("/").rsplit("/", 1)[-1]
        with self._open("DELETE", f"{self.url}/api/bundles/{urllib.parse.quote(bundle_id, safe='')}"):
            pass

    # ---- sharing ----

    def share(self, remote: str, *, slug: str | None = None, password: str | None = None,
              expires_in_hours: float | None = None) -> str:
        """Make a link that lets anyone view and download the file or folder
        without an account, and return it. ``slug`` gives it a readable address
        (/s/<slug>); ``password`` and ``expires_in_hours`` restrict it."""
        payload = {"nodeId": self.stat(remote)["id"], "slug": slug or "",
                   "password": password or "", "expiresInHours": expires_in_hours or 0}
        token = self._json("POST", f"{self.url}/api/shares", payload)["token"]
        return f"{self.url}/s/{urllib.parse.quote(token, safe='')}"


def fetch(url: str, local: str | os.PathLike, *, timeout: float = 60) -> dict:
    """Download a published bundle by its address (no token needed) into
    ``local``, checking every file against the manifest. Returns the manifest."""
    url = url.rstrip("/")

    def get(address: str):
        req = urllib.request.Request(address, headers={"User-Agent": f"server-storage-python/{__version__}"})
        try:
            return urllib.request.urlopen(req, timeout=timeout)
        except urllib.error.HTTPError as e:
            why = {404: "there is nothing at this address", 410: "it was deleted by its owner"}.get(e.code, "the server refused")
            raise StorageError(e.code, {404: "not_found", 410: "gone"}.get(e.code, "error"), f"cannot read {address}: {why}") from None

    with get(f"{url}/{MANIFEST}") as res:
        manifest = json.loads(res.read())
    if manifest.get("schema") != MANIFEST_SCHEMA:
        raise ValueError(f"not a manifest this client understands: {manifest.get('schema')!r}")
    dest = Path(local)
    dest.mkdir(parents=True, exist_ok=True)
    (dest / MANIFEST).write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    for entry in manifest["files"]:
        target = dest.joinpath(*_clean(entry["path"]))
        target.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(dir=target.parent, prefix=".download-")
        try:
            with os.fdopen(fd, "wb") as out, get(_raw(url, entry["path"])) as res:
                shutil.copyfileobj(res, out, _CHUNK)
            if _sha256(Path(tmp)) != entry["sha256"]:
                raise StorageError(200, "mismatch", f"{entry['path']} does not match the manifest")
            os.replace(tmp, target)
        except BaseException:
            Path(tmp).unlink(missing_ok=True)
            raise
    return manifest


def login(url: str, token: str) -> Path:
    """Check an address and token against the server and save them for later
    runs, readable by this user only."""
    Storage(url, token).usage()
    CONFIG_PATH.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(CONFIG_PATH, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump({"url": url.rstrip("/"), "token": token}, f)
    os.chmod(CONFIG_PATH, 0o600)
    return CONFIG_PATH


# ---- command line ----

def _human(n: int) -> str:
    size = float(n)
    for unit in ("B", "KB", "MB", "GB", "TB"):
        if size < 1024 or unit == "TB":
            return f"{int(size)} B" if unit == "B" else f"{size:.1f} {unit}"
        size /= 1024
    return ""


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="server_storage", description="Upload and download files and folders.",
                                 epilog="Set STORAGE_URL and STORAGE_TOKEN in the environment, or run the login command once.")
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("put", help="upload a file or a whole folder")
    p.add_argument("local"); p.add_argument("remote", help="the path it will have on the server")
    p.add_argument("--conflict", choices=["replace", "rename", "error"], default="replace")
    p = sub.add_parser("get", help="download a file or a whole folder")
    p.add_argument("remote"); p.add_argument("local", help="the path it will have here")
    p.add_argument("--zip", action="store_true", help="download a folder as one zip file")
    p = sub.add_parser("ls", help="list a folder")
    p.add_argument("remote", nargs="?", default=""); p.add_argument("-r", "--recursive", action="store_true")
    p.add_argument("--json", action="store_true")
    p = sub.add_parser("cat", help="print a file"); p.add_argument("remote")
    p = sub.add_parser("mkdir", help="make a folder and its parents"); p.add_argument("remote")
    p = sub.add_parser("rm", help="move a file or folder to the trash"); p.add_argument("remote")
    p = sub.add_parser("share", help="make a public link and print it")
    p.add_argument("remote"); p.add_argument("--slug"); p.add_argument("--password")
    p.add_argument("--hours", type=float, help="expire after this many hours")
    p = sub.add_parser("seal", help="make a file or folder final (cannot be undone)"); p.add_argument("remote")
    p = sub.add_parser("publish", help="upload results, freeze them for good and print the address")
    p.add_argument("local", help="a folder of results, or one file")
    p.add_argument("--to", required=True, metavar="PROJECT/EXPERIMENT/RUN", help="where the working copy goes")
    p.add_argument("--title", default=""); p.add_argument("--description", default="", help="what was done and found")
    p.add_argument("--metrics", help="a JSON file of headline numbers")
    p.add_argument("--params", help="a JSON file of settings")
    p.add_argument("--desc", action="append", default=[], metavar="PATH=TEXT", help="what a file shows; repeatable")
    p.add_argument("--external", action="append", default=[], metavar="TITLE=WHERE", help="something kept elsewhere, like a checkpoint; repeatable")
    p.add_argument("--command", default="", help="the command that produced the results")
    p.add_argument("--json", action="store_true", help="print the server's whole answer instead of the address")
    p = sub.add_parser("fetch", help="download a published bundle by its address (no token needed)")
    p.add_argument("url"); p.add_argument("local")
    sub.add_parser("published", help="list what has been published")
    p = sub.add_parser("unpublish", help="delete a published bundle for good"); p.add_argument("bundle", help="its id or address")
    p = sub.add_parser("login", help="save the server address and an API token for later runs")
    p.add_argument("url", nargs="?"); p.add_argument("--token", help="default: asked for without echo")
    sub.add_parser("usage", help="show space used")
    args = ap.parse_args(argv)

    try:
        if args.cmd == "fetch":
            m = fetch(args.url, args.local)
            print(f"fetched {len(m['files'])} file(s) of {m['title']} into {args.local}")
            return 0
        if args.cmd == "login":
            url = args.url or input("Server address: ").strip()
            token = args.token or getpass.getpass("API token (from the API tokens page): ").strip()
            print(f"saved to {login(url, token)}")
            return 0
        s = Storage()
        if args.cmd == "seal":
            s.seal(args.remote)
        elif args.cmd == "publish":
            load = lambda path: json.loads(Path(path).read_text(encoding="utf-8")) if path else None
            if any("=" not in d for d in args.desc + args.external):
                raise ValueError("--desc takes PATH=TEXT and --external takes TITLE=WHERE")
            made = s.publish(args.local, args.to, title=args.title, description=args.description,
                             metrics=load(args.metrics), params=load(args.params),
                             descriptions=dict(d.split("=", 1) for d in args.desc),
                             external=[dict(zip(("title", "target"), e.split("=", 1))) for e in args.external],
                             command=args.command)
            print(json.dumps(made, ensure_ascii=False, indent=2) if args.json else made["url"])
        elif args.cmd == "published":
            for b in s.bundles():
                print(f"{b['createdAt'][:10]}  {b['files']:>4} file(s) {_human(b['bytes']):>10}  {b['title']}  {b['url']}")
        elif args.cmd == "unpublish":
            s.unpublish(args.bundle)
        elif args.cmd == "put":
            sent = s.upload(args.local, args.remote, conflict=args.conflict)
            print(f"uploaded {len(sent)} file(s), {_human(sum(n['size'] for n in sent))}")
        elif args.cmd == "get":
            if args.zip:
                print(s.download_zip(args.remote, args.local))
            else:
                print(f"downloaded {len(s.download(args.remote, args.local))} file(s)")
        elif args.cmd == "ls":
            rows = list(s.walk(args.remote)) if args.recursive else [(n["name"], n) for n in s.list(args.remote)]
            if args.json:
                print(json.dumps([{"path": path, **node} for path, node in rows], ensure_ascii=False))
            else:
                for path, node in rows:
                    folder = node["kind"] == "folder"
                    print(f"{'-' if folder else _human(node['size']):>10}  {path}{'/' if folder else ''}")
        elif args.cmd == "cat":
            sys.stdout.buffer.write(s.read_bytes(args.remote))
        elif args.cmd == "mkdir":
            s.mkdir(args.remote)
        elif args.cmd == "rm":
            s.delete(args.remote)
        elif args.cmd == "share":
            print(s.share(args.remote, slug=args.slug, password=args.password, expires_in_hours=args.hours))
        elif args.cmd == "usage":
            u = s.usage()
            print(f"{_human(u['bytes'])} in {u['files']} file(s)" + (f" of {_human(u['quota'])}" if u.get("quota") else ""))
    except (StorageError, OSError, ValueError) as e:
        print(f"error: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
