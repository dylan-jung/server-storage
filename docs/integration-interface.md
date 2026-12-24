# Connected services: where the design stands

Status: 2026-12-24. The first slice is built and described in the README
("Connected services"). This file keeps what was decided and what is open.

## Decided

- **A service gets a space**, not a screen. A space is a folder with its own
  limit, shown on the Files page beside the owner's files. There is no
  separate integrations area, no declared types and no approval flow.
- **An artifact is what a service stores as one meaningful whole.** What that
  whole is differs per service (a run, a dataset version, a meeting), so the
  server does not define it: an artifact is a folder in the space frozen at
  an address, and the service says what it is through `manifest.json`.
- **Every artifact looks the same**: one row (title, one-line description,
  a few values the service chose) and one side panel. No per-service layout,
  no assumed pictures; an artifact with nothing but opaque files still shows
  its title and file count.
- **Tokens belong to the space.** A service may hold several, each with its
  own rights and expiry, all confined to the space. The owner's own tokens
  are a separate thing on the API tokens page.
- The word is **artifact** (아티팩트), not "unit".

## Open

- What else is policy, and whether it sits on the space or on a token:
  who may read an artifact (anyone with the address, or only the service),
  how long artifacts are kept, per-token limits or sub-folders.
- Versions: a service replacing an artifact under the same name while old
  addresses keep working.
- "Cited by": showing where an artifact is referred to needs the service to
  tell us.
- Disconnecting a service, and what happens to its artifacts.
- Whether the older Published page and the seal feature should go, now that
  spaces cover them.
- What the owner's own (global) tokens should become.
