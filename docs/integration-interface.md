# Integration interface (draft 0)

> **Superseded in part (2026-12-24).** The owner agreed to a simpler model, and
> the first slice of it is built:
>
> - A connected service gets a **space**: a folder of its own with its own
>   limit, listed under "Connected services" on the Files screen, apart from
>   the owner's files. `POST /api/spaces {"name","quotaMB"}` makes it and
>   answers once with the service's token (reads, freezes and accepts uploads
>   inside the space only); `GET /api/spaces`; `PATCH /api/spaces/<id>`.
> - An **artifact** is a folder in a space that was frozen at an address
>   (upload ticket + finish, or `POST /api/bundles`). The folder is sealed,
>   so folder and address stay the same thing. In listings it carries
>   `artifact: {id,url,title,description,values,files,bytes,createdAt}`,
>   taken from its `manifest.json` (`description`, `metrics`).
> - There is no separate integrations screen, no type declaration and no
>   approval step. Policy is a setting of the space; so far only the limit.
>
> What follows is the earlier, heavier draft. Read it for ideas (versions,
> read policy, retention, references), not as the plan.

> Naming: what this draft calls a **unit** is called an **artifact** (아티팩트) in
> the UI and will be `Artifact` in code; "unit type" reads "artifact type".
> The owner's main screen groups artifacts **by service**.


Status: **draft, not implemented.** Sections marked *(today)* describe what the
server already does; everything else is proposed.

This is the interface between server-storage and a service that keeps things
in it (a lab notebook, a paper reader, a workflow engine). It exists so that a
second service can be connected without changing the server, and so that the
owner can see and govern what each service stores.

The interface has two sides, and a service only ever touches these:

- what a service **declares**: its unit types (§2) and the policy it wants (§3);
- what a service **calls**: connect, store a unit, read, find and tend (§4).

Inside the server the same boundary is one port: a unit type is data that
answers "is this commit valid?" and "what goes where on screen?". Use cases
depend on that port and on no particular service.

## 1. Ideas

**Integration.** One connected service. The owner creates it; it has a name, a
space of its own, credentials, a policy and a set of unit types. Nothing an
integration stores appears among the owner's ordinary files.

**Unit.** The one meaningful thing a service stores at a time: one experiment
run, one paper with its notes, one export. A unit is files plus described
facts about them. It is what gets an address, what the owner sees as one row,
and what policy applies to. Files are never addressed on their own.

**Unit type.** What a unit *is* differs per service, so each integration
declares its types. A type says how a unit is named, which facts it must
carry, whether it can change, and how to show it. The server knows no type in
advance: a type is data, not code.

**Policy.** Limits and rules the owner sets per integration (and may tighten
per type). A service can ask for a policy; only the owner grants it.

```
owner ── creates ──> Integration ── declares ──> Unit type
                          │                          │
                       policy                    instance of
                          │                          │
                          └────── governs ──────>   Unit ── has ──> files, facts, address
```

## 2. A unit type

Declared by the service, approved by the owner.

```json
{
  "type": "labbook.run",
  "version": 1,
  "title": "Experiment run",
  "key": ["project", "experiment", "run"],
  "change": "frozen",
  "facts": {
    "description": {"kind": "text", "required": true},
    "metrics":     {"kind": "map"},
    "params":      {"kind": "map"},
    "command":     {"kind": "text"},
    "code":        {"kind": "object"}
  },
  "files": {
    "kinds": ["figure", "table", "log", "config", "text", "data", "code", "other"],
    "describe": ["figure", "table"]
  },
  "summary": {"lead": "description", "values": ["metrics.web_acc", "metrics.loss"]}
}
```

- `key`: the names of the parts that identify a unit inside the integration.
  A run has three; a paper might have one (`["paper"]`). The server stores and
  lists units by key and never interprets the parts.
- `change`: how a unit may change after it is committed.
  - `frozen`: never. One address, one content, for good. *(today: bundles)*
  - `versioned`: a new commit under the same key makes a new revision; every
    revision keeps its own address; the unit's address shows the latest.
  - `live`: files may be replaced in place; an address shows whatever is
    there now. For mirrors and sync, where citing is not the point.
- `facts`: what the service must or may say about a unit. `kind` is one of
  `text`, `number`, `flag`, `time`, `map` (flat string→scalar), `list`,
  `object` (kept, not interpreted), `link`. Facts not declared are kept and
  shown as raw details, never dropped.
- `files.describe`: file kinds that must come with a description. A commit
  without one is refused. This is how "store it tidily" is enforced rather
  than hoped for.
- `summary`: the only say a type has over how a unit looks. It names which
  fact is the one-line description and up to three values worth showing in a
  list. Nothing else is configurable: a service cannot choose a layout, ship
  markup or scripts, or add columns.

### One screen for every service

Units from every service are shown by the same two screens, so the UI does not
change shape as services are added, and a kind of data nobody foresaw still
shows up properly.

- **A row** is always: title, one-line description, key, the summary values
  the unit has (none is fine), service and type, where it is cited, date.
  There is no picture slot and no per-type column; a missing piece leaves no
  gap.
- **A unit's page** is built from what the unit contains, not from its type.
  A section appears only when there is something for it: values (facts),
  figures (image files), table preview (csv, tsv, parquet), text preview (md,
  txt, log), audio or video, then always the file list. A unit made only of
  an opaque binary still gets its title, values and file list.
- More services means more entries in the service filter and more rows in
  the service table, nothing else.

## 3. Policy

Set per integration; a type may only narrow it.

| Rule | Values | Default |
|---|---|---|
| `space` | bytes the integration may hold | 1 GB |
| `unit.bytes`, `unit.files` | per unit | 200 MB, 2000 |
| `unit.accept` | file extensions allowed, or all | all |
| `read` | `link` (anyone with the address), `login`, `service` (only the integration) | `link` |
| `keep` | `forever`, or a duration after which units are removed | `forever` |
| `remove` | who may delete a unit: `owner`, or `owner+service` | `owner` |
| `upload` | `ticket` only, or `ticket+credential` | `ticket` |
| `ticket.seconds` | longest a ticket may live | 3600 |

A service states what it needs when it connects (§4.1); the owner sees that as
a plain list ("wants to keep up to 2 GB, readable by anyone with the link,
never deleted") and approves, narrows or refuses.

## 4. The exchange

All requests carry `Authorization: Bearer <credential>` unless noted. All
errors are `{"code", "error"}` with the HTTP status. *(today)*

### 4.1 Connect

1. The owner creates an integration in the web UI and gets a **connection
   credential** to paste into the service. *(today: an API token of level
   `issue`, confined to a folder)*
2. The service introduces itself:
   ```
   PUT /api/integration
   {"protocol": 1, "name": "labbook", "url": "https://…",
    "types": [ …unit types… ],
    "wants": {"space": 2147483648, "read": "link", "remove": "owner"}}
   ```
   → `200 {"state": "active" | "pending", …}`. New types or a wider policy than
   granted put the integration in `pending` until the owner approves them in
   the UI; what was already granted keeps working meanwhile.
3. `GET /api/integration` → name, state, granted policy, space used, types.
   *(today: `GET /api/me`)*

### 4.2 Store a unit

```
POST /api/units {"type": "labbook.run", "key": ["vision", "aug-sweep", "r7"], "seconds": 600}
  → 201 {"unit": "<id>", "ticket": "sut_…", "putUrl": "https://…/u/sut_…/", "expiresAt": "…"}
PUT  <putUrl><path>            one new file; no other credential needed
POST <putUrl>commit {"title": "…", "facts": {…}, "files": [{"path", "kind", "title", "description"}], "external": […]}
  → 201 {"id", "url", "manifestUrl", "revision", "sha256", "createdAt", "files", "bytes"}
```

- The ticket is the only thing the uploading machine holds. It can add new
  files to this one unit and commit once; it reads, lists and deletes nothing.
  *(today: `POST /api/uploads`, `PUT /u/…`, `POST /u/…/finish`)*
- Commit validates against the type and the policy and answers `400` with
  every problem at once (`"figures/acc.png: a figure needs a description"`).
- Committing identical content under the same key returns the existing unit.
- For `frozen` types a key is used once; for `versioned` a second commit adds
  a revision; for `live` the service may `PUT` again with a new ticket.
- A ticket that expires uncommitted leaves nothing behind.

### 4.3 Read a unit

No credential when the policy says `read: link`.

```
GET /a/<id>                  the page people open
GET /a/<id>/manifest.json    facts and file list
GET /a/<id>/raw/<path>       one file
GET /a/<id>@<revision>/…     a fixed revision of a versioned unit
```

Any origin, `Range`, `HEAD`, `ETag` = sha256; immutable caching for frozen
units and fixed revisions. A removed unit answers `410 gone`. *(today, for
frozen units)*

The manifest envelope:

```json
{"protocol": 1, "id": "…", "integration": "labbook", "type": "labbook.run", "typeVersion": 1,
 "key": ["vision", "aug-sweep", "r7"], "revision": 1, "title": "…", "createdAt": "…",
 "facts": {…}, "files": [{"path", "kind", "title", "description", "mediaType", "size", "sha256"}],
 "external": [{"title", "target", "note"}]}
```

### 4.4 Find and tend units

```
GET    /api/units?type=&key=vision/aug-sweep&after=<cursor>   → {"units": […], "next": "…"}
GET    /api/units/<id>
POST   /api/units/<id>/refs {"url": "https://labbook…/note/…", "title": "…"}
DELETE /api/units/<id>/refs  {"url": "…"}
DELETE /api/units/<id>            only if the policy says the service may
```

`refs` is the service telling the storage where a unit is used. The owner then
sees "cited by 2 notes" next to a unit and is warned before deleting one that
something still points at.

### 4.5 Hearing back *(later)*

`"notify": "https://…"` at connect; the server posts `unit.removed`,
`unit.expiring`, `policy.changed`, signed with the connection credential, so a
service need not discover a dead link by fetching it.

## 5. What the owner sees

- **Units**, apart from My files: every unit of every service in one list of
  identical rows, filtered by service or type, sorted by date, key or "not
  cited". Picking a service keeps the same screen and adds one strip with its
  state, space and policy in a sentence.
- **A unit** opens as the content-driven page above, the same one a visitor
  gets at `/a/<id>`, plus an owner's side panel: address and who can read it,
  versions, where it is cited, delete.
- **Service management** is one table: state, unit types, units, space, read,
  keep, remove, last activity; requests for a new type or a wider policy sit
  above it as sentences to approve or refuse.

## 6. From here to there

Kept as is: `/a/<id>` addresses and what they answer; upload tickets; token
levels. labbook's manifests (`schema: "labbook-artifact/1"`) stay readable
forever at their addresses.

Changes:

1. Integrations become records (name, space, policy, types) instead of a
   token plus a folder convention; tokens and tickets belong to one.
2. Bundles become units with a type and a key; the manifest gains the
   envelope above. `labbook.run` is the first type, shipped as data.
3. Validation and display read the type instead of code written for labbook.
4. Policy moves from server-wide settings and token flags to the integration.
5. The integration's space leaves My files; the Integrations UI replaces the
   Published list.

## 7. Decided for version 1

- `change` is `frozen` or `versioned`. `live` is left out: it does not fit
  citing, and it is the largest to build. (Remove it from §2 when implementing.)
- A unit type belongs to the integration that declares it; types are not
  shared between integrations.
- No private facts: everything in a unit's manifest is readable by whoever
  may read the unit.

## 8. Open questions

- `read: login` needs accounts other than the owner's, which do not exist yet.
