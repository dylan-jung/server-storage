# cabinet

A self-hosted file storage and sharing server: one binary with a web UI.

- Folders, multi-file and whole-folder upload with progress, rename, move
- Everything is private; others get in only through share links you create
  (random or a readable address like `/s/docs`, optional password and expiry)
- QR code and a direct file address for every link
- Download a folder or a selection as a zip, streamed (no temp files, any size)
- Trash with restore; permanently deleted after a retention period
- Previews for images, video, audio, PDF, text; markdown rendering and editor
- File contents on local disk **or** in S3-compatible storage, Google Cloud
  Storage or Azure Blob — chosen with one setting

## Run

```sh
docker compose up -d --build
```

Open the site and create the admin account on the setup page (or set
`ADMIN_USERNAME` / `ADMIN_PASSWORD`). There is one admin; everyone else is a
visitor who sees only what a share link gives them.

Without Docker: `cd web && npm ci && npm run build`, then
`go run ./cmd/server` and open http://localhost:8080.

## Configuration

All settings are environment variables.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `:8080` | Listen address |
| `DATA_DIR` | `./data` | Database, and blobs when storage is local |
| `DATABASE_PATH` | `<DATA_DIR>/storage.db` | SQLite file |
| `STORAGE_URL` | *(empty: local disk)* | Where file contents go, see below |
| `ADMIN_USERNAME`, `ADMIN_PASSWORD` | | Create the admin on first start; a changed password is applied on restart |
| `MAX_UPLOAD_MB` | `0` (no limit) | Largest single upload |
| `QUOTA_MB` | `0` (no limit) | Total storage the account may use, trash included |
| `TRASH_DAYS` | `30` | Days before trashed items are deleted; `0` keeps them forever |
| `TRUST_PROXY` | `false` | Believe `X-Forwarded-*`; set to `true` behind a reverse proxy |

### Storage backends

| Backend | `STORAGE_URL` | Credentials |
|---|---|---|
| Local disk | *(empty)* | — |
| AWS S3 | `s3://bucket?region=ap-northeast-2` | `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` |
| S3-compatible (R2, MinIO, B2, …) | `s3://bucket?endpoint=https://host&region=auto` | same as S3 |
| Google Cloud Storage | `gs://bucket` | `GOOGLE_APPLICATION_CREDENTIALS` |
| Azure Blob | `azblob://container` | `AZURE_STORAGE_ACCOUNT`, `AZURE_STORAGE_KEY` |

The cloud backends go through the [Go CDK](https://gocloud.dev/howto/blob/);
its documentation lists every URL parameter.

Files are stored under opaque keys; names and folder structure live only in
the database. That is what lets rename and move work instantly on every
backend — and it means **the database must be backed up**: without it the
blobs are nameless.

## For scripts and agents

Make a key on the **Settings** page and send it as
`Authorization: Bearer cab_…`. That page lists every key: each connected
service with its own keys, and the master keys, which act as you. A key can
expire; master keys are made only from a login. Files are addressed by path:

| Request | Does |
| --- | --- |
| `PUT /api/fs/<path>` | Store the request body there; folders on the way are made; replaces by default (`?conflict=error\|rename`) |
| `GET /api/fs/<path>` | A file's bytes, or a folder's listing as JSON (`?stat` describes a file, `?zip` downloads a folder) |
| `POST /api/fs/<path>` | Make the folder and its parents |
| `DELETE /api/fs/<path>` | Move to the trash |

```sh
curl -T report.pdf -H "Authorization: Bearer $CABINET_TOKEN" https://storage.example.com/api/fs/reports/2026/report.pdf
```

`sdk/python/cabinet.py` wraps this for Python and the shell, with
recursive folder upload and download; it is one file with no dependencies:

```sh
export CABINET_URL=https://storage.example.com CABINET_TOKEN=cab_…
python cabinet.py put ./out builds/42     # only changed files are sent again
python cabinet.py get builds/42 ./copy
python cabinet.py share builds/42 --hours 24
```

A token has one of three access levels: `write` (everything), `read`, or
`publish` (read, plus freezing bundles; it cannot upload, change or delete
anything, so it suits a service that only browses and publishes).
`GET /api/me` tells a caller whether its credential works and what it may do:
`{"via":"token","name":"...","access":"publish","canWrite":false,"canPublish":true}`.

A fourth level, `issue`, is `publish` plus handing out **upload tickets**, and
can be confined to one folder (`uploadsBelow`). It is for a service that lets a
person's own machine upload without keeping a lasting credential there:

```
POST /api/uploads {"prefix": "labbook/project/run", "ttlSeconds": 600}   (token)
     -> 201 {"ticket", "putUrl", "path", "expiresAt"}      the folder must be new
PUT  <putUrl><relative/path>      add one new file (never replaces); no other credential
POST <putUrl>finish {"title"}     freeze into a bundle; same answer as POST /api/bundles
```

A ticket can do only that: it reads nothing, lists nothing, deletes nothing and
dies on finish or after its lifetime (default 10 minutes, at most an hour, at
most 2000 files). An upload abandoned unfinished is moved to the trash.

### Connected services

A service that stores things here (a lab notebook, a pipeline) gets a
**space**: a folder of its own with its own limit, listed under *Connected
services* on the Files page, apart from your files. What the service stores
there as one whole is an **artifact**: a folder frozen at an address, shown
with its title, description and a few values.

Connect a service on the Files page, then add tokens in the space's settings.
A space can hold several keys, each with its own rights (`read`, `publish`,
`issue` or `write`) and expiry. A key of a space works inside that space
only; up to `issue` it never changes or deletes anything and new artifacts
arrive through upload tickets, while `write` may also change and delete
there. The keys are shown at the top of the space and, for all connections
together, on the Settings page.

| Request (owner's login) | Does |
| --- | --- |
| `POST /api/spaces {"name","quotaMB"}` | Make a space (`quotaMB` 0 = no limit of its own) |
| `GET /api/spaces` | Spaces with their use, limit and number of artifacts |
| `PATCH /api/spaces/<id> {"quotaMB"}` | Change the limit |
| `GET`, `POST /api/spaces/<id>/tokens` | List tokens; add one with `{"name","access","expiresInDays"}` |

A folder listing marks an artifact with
`artifact: {id, url, title, description, values, files, bytes, createdAt}`,
read from the `description` and `metrics` of its `manifest.json`.

### Publishing results that must not change

A **bundle** is a frozen copy of a folder (or one file). It keeps the content
as it was, whatever later happens to the files it was made from; anyone who has
its address can read it without logging in; it has no expiry. It is made only
inside the space of a connected service: the path starts with the space, and
freezing or asking for an upload ticket anywhere else answers 400.

```
POST   /api/bundles {"path": "space/run", "title": "..."}   (token)
       -> 201 {"id", "url", "manifestUrl", "sha256", "createdAt", "files", "bytes"}
          200 with the existing bundle when the same content was already frozen
GET    /api/bundles                 list (token)
PATCH  /api/bundles/<id>            {"context":[{kind,id,name}]}: correct what it belongs to
DELETE /api/bundles/<id>[?files]    delete for good: the owner, a master key, or a connection's
                                    write token for an artifact of its space; ?files also
                                    moves the folder it was frozen from to the trash

GET    /a/<id>                      the page people open
GET    /a/<id>/manifest.json        what is in it (schema "labbook-artifact/1")
GET    /a/<id>/raw/<path>           one file
```

The read addresses answer any origin (`Access-Control-Allow-Origin: *`), support
`Range` and `HEAD`, carry the file's sha256 as `ETag` and are cacheable forever.
HTML, SVG and XML are served with `Content-Security-Policy: sandbox`. After a
delete all three answer `410 {"error":"gone"}`; an id that never existed is 404.

The manifest is built by the server. A `manifest.json` in the frozen folder
supplies what only the author knows (`title`, `description`, `project`,
`experiment`, `run`, `code`, `command`, `params`, `metrics`, `external`, and per
file `title`, `description`, `kind`); unknown fields are kept; `id`, `createdAt`
and each file's `mediaType`, `size`, `sha256` come from the server. A manifest
that describes a file that is not there is refused. Bundles share stored content
with the library instead of copying it, and what they hold counts toward the quota.

`cabinet.py publish <folder> --to space/run --title "..."`
uploads, writes the manifest, freezes and prints the address; `fetch <address>
<folder>` downloads and verifies a bundle without a token; `login` saves the
address and token in `~/.config/cabinet/config.json`.

### What an artifact belongs to

Where an artifact is kept says nothing about what it is part of. A service
gives that separately, as `context`: a short list of `{kind, id, name}`
(a project, a note, a meeting; the kinds are the service's own), with the
request that freezes (`POST /api/bundles`, a ticket's `finish`). It is kept
beside the frozen content, not in it, so it can be corrected later with
`PATCH /api/bundles/<id>` when a name changes or a thing moves; the address
and the content stay. `GET /api/bundles?context=<id>` lists what belongs to
one thing. Each artifact also carries `storedBy`, the key it came in
through (`{id, name}`, the name as it was then): the key that froze it, or the
one that handed out its upload ticket. It is absent when the owner made it
signed in.

A key of a space may be made with `keepDays` (`POST /api/spaces/<id>/tokens
{"name", "access", "expiresInDays", "keepDays"}`): each artifact it stores then
carries `keptUntil`, fixed when it is made, and is deleted with its folder once
that passes (the folder goes to the trash first, so it can still be restored
for as long as the trash keeps things). Without it artifacts are kept for
good. Changing or revoking the key later does not move the date. A service is therefore free to store under paths made of ids only,
such as `<space>/<upload id>`.

### Signing in through a sign-in service

By default the owner logs in with a username and password kept here. With
`SSO_ISSUER` (an OpenID Connect issuer) and `SSO_OWNER_EMAIL` set, people
log in there instead and the password login is off: `/auth/login?next=<path>`
sends the browser to the issuer (authorization code with PKCE, public client
`SSO_CLIENT_ID`, default `cabinet`) and `/auth/callback` checks the ID token
(ES256) and opens the session. The first sign-in with that verified address
ties the owner to that account at the issuer; afterwards only that account
gets in, whatever its address. Master keys and connection tokens are
unaffected. Register `<origin>/auth/callback` and, for logging out,
`<origin>/` with the issuer.

### Connecting by approval

A service can be connected without anyone carrying a token:

1. The service asks: `POST /api/connect/requests {"service","space","access","returnUrl"}`
   (no credential; a few may wait at a time) and gets
   `{requestId, approveUrl, claimSecret, code, expiresAt, intervalSeconds}`.
   It shows `code` and sends the person to `approveUrl`. A request lasts ten minutes.
2. The owner opens `approveUrl`, checks the code, and approves or declines.
   What the owner chooses (space, limit, access no greater than asked, token
   expiry) replaces what was asked. With a `returnUrl` (https, or http on
   localhost) the browser goes back there with `requestId` and `result`.
3. The service collects: `POST /api/connect/requests/<id>/token {"claimSecret"}`
   answers `{"pending":true}` until decided, then once
   `{token, space, access, quotaBytes, expiresAt?}`. Declined is 403; run out
   or already collected is 410.

`skills/cabinet/` is the same client packaged as an agent skill: copy
the folder into an agent's skills directory.

## Maintenance commands

```sh
server import <dir>    # copy a directory tree into the library root
```

Symbolic links are skipped; a name that already exists gets a numbered copy.

## Upload from the command line

```sh
curl -c jar -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"..."}' https://host/api/login
curl -b jar -X POST -T report.pdf \
     'https://host/api/nodes/root/files?name=report.pdf&conflict=rename'
```

`conflict` is `error` (default), `rename` or `replace`. A shared file is
served directly at `/s/<link>/raw`, and files in a shared folder at
`/s/<link>/raw/<path/to/file>`.

## Architecture

Clean architecture; dependencies point inward only.

```
cmd/server            composition root: picks an adapter for every port
internal/domain       entities and rules (names, who may read)
internal/usecase      one action each; declares the ports it needs
internal/usecase/port interfaces: BlobStore, repositories, hasher, clock
internal/adapter      sqlite, blob/local, blob/cloud, httpapi, crypto
internal/infra        configuration
web                   React app, embedded into the binary
```

- **Permission checks live in the domain** (`domain.CanRead`, `CanWrite`).
  The HTTP layer only works out who is calling; every way in gets the same
  rules.
- **Storage is one small port** (`port.BlobStore`: Put/Get/Delete/Stat/List
  on opaque keys, content as streams). Each driver must pass the shared
  contract in `internal/adapter/blob/blobtest`.
- **Writes are ordered so the tree never points at missing bytes**: content
  is stored first and recorded second (and removed again if recording
  fails); deletion removes the record first and the bytes second.
- **The layering is enforced**: `internal/archtest` fails `go test` when a
  package imports something its layer must not know.
- **Use case tests run on in-memory fakes only**, so a use case that reaches
  for a real database or disk cannot be tested.

## Development

```sh
go test ./...                    # everything, including the layer check
cd web && npm run dev            # UI with hot reload, proxies to :8080
```

## Security notes

- Passwords are hashed with argon2id; sessions are stored hashed.
- Uploaded files are served with `nosniff`; HTML/SVG are sandboxed so their
  scripts cannot act as this site.
- State-changing requests from other sites are refused.
- Login and share-password attempts are rate limited per client.

## Not built yet

Postgres, webhooks, per-space policies beyond the limit (who may read,
how long things are kept, versions), disconnecting a space, OIDC login, resumable (tus) uploads, a
command to move blobs between storage backends, and cleanup of blobs
orphaned by a crash mid-upload.
