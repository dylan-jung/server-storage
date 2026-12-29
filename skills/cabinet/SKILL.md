---
name: cabinet
description: Upload, download, list and share files and whole folders on the user's cabinet instance (a self-hosted file store). Use when asked to put a file or folder "on storage", fetch something from it, publish a share link for a report or build output, or keep artifacts somewhere other people or other sessions can reach.
---

# cabinet

`scripts/cabinet.py` (next to this file) talks to the server. It needs
Python 3.9+ and nothing else. It reads two environment variables:

- `CABINET_URL`: the server address, e.g. `https://storage.example.com`
- `CABINET_TOKEN`: an API token, which starts with `cab_`

If they are not set it uses what `login` saved in
`~/.config/cabinet/config.json`. If neither exists, ask the user to make
a key on the server's "Settings" page and to run
`python scripts/cabinet.py login <server address>` themselves (it asks
for the token without showing it). Never print the token or write it into a
file you commit.

## Paths

A remote path is relative to the top of the library, e.g. `projects/2026/report`.
It always names the thing itself, not the folder to put it in:

- `put a.pdf docs/a.pdf` — right
- `put a.pdf docs/` — wrong: this would store the file under the name `docs`

Folders work the same way: `put ./out builds/42` makes the remote folder
`builds/42` hold what `./out` holds. Missing parent folders are made.

## Commands

```sh
S="python <this skill's directory>/scripts/cabinet.py"

$S put ./out builds/42            # upload a folder (or a file), recursively
$S get builds/42 ./copy           # download a folder (or a file), same structure
$S get builds/42 ./42.zip --zip   # a folder as one zip, built by the server
$S ls builds                      # what is in a folder; -r for everything below
$S ls builds -r --json            # the same as JSON, for parsing
$S cat notes/todo.md              # print a file
$S mkdir builds/43
$S rm builds/41                   # moves to the trash; the owner can restore it
$S share builds/42 --hours 24     # prints a public link; also --slug, --password
$S usage
```

Uploading a folder again only sends the files whose content changed. A file
that already exists is replaced; pass `--conflict rename` to keep both or
`--conflict error` to fail instead.

## Publishing experiment results

When results are finished and will be cited (in a lab notebook, a report, a
message), do not just `put` them: `publish` them.

```sh
$S publish ./out --to "my-agent/aug-sweep-run-7" --title "Augmentation sweep" \
   --description "Compares three augmentation strengths; medium wins by 5 points." \
   --metrics ./metrics.json --params ./params.json \
   --desc "figures/acc.png=Accuracy for the three settings" \
   --desc "table.csv=Final accuracy per setting" \
   --external "checkpoint=vm-18:/data/ckpt/run-7.pt" \
   --command "python train.py --aug medium"
```

It prints one line: an address like `https://<server>/a/<id>`. That address

- opens in a browser with no login, showing the figures, metrics and files;
- never changes: it holds the content as it was when published, even if the
  uploaded folder is later overwritten or deleted;
- never expires. It only stops working (answering "gone") if the owner deletes it.

So it is safe to write into notes. For a labbook note, add a line with only
`[title](address)` under the claim it supports. One file inside the bundle is
`<address>/raw/<path>`; the machine-readable list is `<address>/manifest.json`.

`--to` is `<space>/<run>`. The first part must be the space of a connected
service: results are kept only there, and the server answers 400 for any
other folder. With a key of one service, that is its space (the one
folder `$S ls` shows). With a master key, use the space the user names; if there is none
for this work, ask the user to connect one on the Settings page. Use a new
run name for every new result. `publish` also takes a single file instead of
a folder.

Put the folder in order **before** publishing; a published bundle cannot be edited:

- Only what is worth keeping: figures, tables, metrics, the script and config
  that produced them, a short write-up. No caches, temporary files or secrets:
  anyone with the address can read everything in it.
- No checkpoints or datasets (space is limited). Name where they are with `--external`.
- Clear file names; a `--desc` for every figure and table saying what it shows;
  a `--description` saying what was done and what was found.
- A changed result is a new publish to a new run name, giving a new address.
  Never try to "update" a published one; the old address keeps the old result.

Publishing the same content twice returns the same address. If `--to` already
holds files that are not in the local folder, publish refuses: pick a new run name.

```sh
$S fetch <address> ./copy      # download a bundle anywhere, no token; verifies every file
$S published                   # list what has been published
$S unpublish <address>         # delete for good; only when the user asks
```

## From Python

```python
import sys; sys.path.insert(0, "<this skill's directory>/scripts")
from cabinet import Cabinet, CabinetError

s = Cabinet()
s.upload("./out", "builds/42")
s.write_text("builds/42/STATUS", "ok\n")
for path, node in s.walk("builds/42"):
    print(path, node["kind"], node["size"])
link = s.share("builds/42", expires_in_hours=24)

made = s.publish("./out", "my-agent/aug-sweep-run-7", title="Augmentation sweep",
                 description="…", metrics={"acc": 0.91},
                 descriptions={"figures/acc.png": "Accuracy for the three settings"})
made["url"]   # https://<server>/a/<id>
```

## When something fails

- `404 … check the path and the token`: the path is wrong, or the token is
  wrong, expired or revoked. The server does not say which.
- `403 forbidden`: the token is read-only.
- `409 sealed`: this is part of an artifact, which never changes.
  Write somewhere else; do not look for a way around it.
- `507 quota_exceeded`: the storage is full; tell the user rather than deleting
  things to make room.
- A share link gives anyone who has it access. Create one only when the user
  asked for a link or for something to be shared.
