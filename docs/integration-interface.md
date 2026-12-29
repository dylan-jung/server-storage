# The model: owner, connections, spaces, artifacts

Status: 2026-12-24. Agreed as the concept for the whole product. This file
is the reference for the words used in the code, the API and the screens;
when one of them says something else, it is the one to change.

## The four things

| Word | What it is |
|---|---|
| **Owner** | The person who logs in. May do everything. |
| **Connection** | Anything that comes in from outside to store or fetch: a service such as labbook, a script, an agent given a narrow job. |
| **Space** | The folder a connection owns, with its limit. A connection sees nothing outside its space. |
| **Artifact** | A folder inside a space, frozen as one whole at an address. It no longer changes; it can only be deleted whole. |

A connection is the aggregate: its name, its space, its limit and its tokens
live and die together. What an artifact means (a run, a dataset version, a
meeting) is the service's business; it says so in `manifest.json`, and every
artifact is shown the same way: one row and one side panel.

Share links are a separate thing: the owner handing a file or folder to a
person. They are not connections and have no tokens.

## Keys

There are two kinds of token and nothing in between.

- **Master key.** Acts as the owner everywhere, settings included: files,
  trash, share links, connections and their tokens. For the owner's own
  agent. Master keys are made, listed and revoked from a login only, so a
  leaked one cannot mint more or undo its own revocation. The password is
  also changed from a login only.
- **Connection token.** Belongs to one connection and is confined to its
  space. A connection may hold several.

## Policy

Policy sits on the token, except the limit.

| Where | What |
|---|---|
| Connection | The limit of its space (how much it may hold in total). |
| Token | Access level, expiry, what it may read, how long what it stores is kept. |

Access levels of a connection token, each including the ones before it:

1. `read`: read what is in the space.
2. `publish`: also freeze a folder into an artifact.
3. `issue`: also hand out upload tickets (how a browser or a job uploads
   without holding the token).
4. `write`: also add, change and delete files in the space directly. It
   cannot rename, move or delete the space itself.

Because reading and keeping are per token, the server records which token
stored each artifact.

- **Read**: a token reads either the whole space or only what it stored
  itself. Whether an artifact's address opens for anyone or only with a
  token of the connection is chosen by the token that freezes it.
- **Keep**: a token may carry a number of days; what it stores is deleted
  that long after it was stored. No number means kept until deleted.

## What goes away

- Tokens that are neither a master key nor a connection's: the old global
  read, publish and issue tokens.
- The Published page. Everything frozen is an artifact of some space and is
  shown there.
- Seal as something a person or program asks for. Freezing an artifact is
  the only way a folder becomes unchangeable.
- The word "bundle", in the screens and then in the code.

## Order of work

1. Keys: master key and connection tokens with `write`. (Server side done on
   the working branch; screens not yet.)
2. Remove the Published page and the seal request; a folder is frozen only
   inside a space. (Done: freezing and upload tickets answer 400 outside
   every space. Artifacts made before that stay where they are.)
3. Words in the code follow this file: `Connection` (with its space) and
   `Artifact`, from the domain out to the tables and the web app. (Done. The
   HTTP paths `/api/spaces` and `/api/bundles` and the `"bundles"` key keep
   their names for now, because clients read them.)
4. Token policy: record who stored what (done: each artifact keeps the key
   it came in through), keeping (done: a key may say for how many days what
   it stores is kept; the date is fixed on each artifact), then read scope.
5. Screens: a proposal on the design canvas first.

## Still open

- Versions: replacing an artifact under the same name while old addresses
  keep working.
- "Cited by": showing where an artifact is referred to needs the service to
  tell us.
- Disconnecting: what happens to a connection's artifacts when it is removed.
