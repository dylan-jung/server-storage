import { Fragment, useEffect, useMemo, useRef, useState, type DragEvent, type MouseEvent } from 'react';
import { api, archiveUrl, contentUrl, mainScope, sharePageUrl, upload, ApiError, type Artifact, type Conflict, type Node, type Space } from './api';
import { NotFound } from './App';
import { MoveDialog, ShareDialog } from './dialogs';
import { ask, EmptyState, FileIcon, Icon, Link, Menu, MenuButton, navigate, toast, useLoad, type MenuItem } from './ui';
import { copyLink, describeShare } from './dialogs';
import { errorMessage, formatDate, formatSize, isEditable, kindLabel, kindOf } from './util';

type Sort = 'name' | 'updatedAt' | 'size';
type View = 'list' | 'grid';

interface Pending {
  file: File;
  /** Folder path relative to the current folder; "" for the folder itself. */
  dir: string;
}

interface UploadRow {
  key: number;
  name: string;
  progress: number;
  state: 'waiting' | 'running' | 'done' | 'failed';
  note?: string;
}

const folderHref = (id: string) => (id === 'root' ? '/' : `/f/${id}`);
const hrefOf = (n: Node) => (n.kind === 'folder' ? folderHref(n.id) : `/v/${n.id}`);
// What a service chose to say about an artifact, short enough for a row.
const valuesOf = (a: Artifact) =>
  Object.entries(a.values ?? {}).filter(([, v]) => typeof v === 'number' || typeof v === 'string' || typeof v === 'boolean');

export function Browser({ folderId, onChange }: { folderId: string; onChange: () => void }) {
  const listing = useLoad(() => api.describe(mainScope, folderId), [folderId]);
  const [query, setQuery] = useState('');
  const [results, setResults] = useState<Node[] | null>(null);
  const [sort, setSort] = useState<{ by: Sort; desc: boolean }>({ by: 'name', desc: false });
  const [view, setView] = useState<View>(() => (localStorage.getItem('ss-view') as View) || 'list');
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [uploads, setUploads] = useState<UploadRow[]>([]);
  const [dragging, setDragging] = useState(false);
  const [menu, setMenu] = useState<{ x: number; y: number; items: MenuItem[] } | null>(null);
  const [sharing, setSharing] = useState<Node | null>(null);
  const [moving, setMoving] = useState<Node[] | null>(null);
  const [peek, setPeek] = useState<string | null>(null);
  const spaces = useLoad(() => (folderId === 'root' ? api.listSpaces().then((r) => r.spaces) : Promise.resolve([] as Space[])), [folderId]);
  const [connected, setConnected] = useState<Space | null>(null);
  const busy = useRef(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const dirInput = useRef<HTMLInputElement>(null);

  useEffect(() => {
    setSelected(new Set());
    setPeek(null);
    setQuery('');
  }, [folderId]);

  // Typing searches the whole library, not just the open folder.
  const q = query.trim();
  useEffect(() => {
    if (!q) {
      setResults(null);
      return;
    }
    const timer = setTimeout(() => {
      api.search(q).then((r) => setResults(r.results), () => setResults([]));
    }, 200);
    return () => clearTimeout(timer);
  }, [q]);

  // A service's space is listed apart from the owner's own files.
  const spaceRoots = new Set((spaces.data ?? []).map((s) => s.rootId));
  const children = (listing.data?.children ?? []).filter((n) => !spaceRoots.has(n.id));
  const rows = useMemo(() => {
    if (results) return results;
    const cmp = (a: Node, b: Node) => {
      const d = sort.by === 'name'
        ? a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' })
        : a[sort.by] - b[sort.by];
      return sort.desc ? -d : d;
    };
    // Folders stay on top whatever the order.
    return [...children].sort((a, b) => (a.kind === b.kind ? cmp(a, b) : a.kind === 'folder' ? -1 : 1));
  }, [listing.data, spaces.data, results, sort]);

  if (listing.loading && !listing.data) return <p className="page-note muted">Loading…</p>;
  if (!listing.data) {
    return listing.error instanceof ApiError && listing.error.status === 404
      ? <NotFound />
      : <p className="page-note error">Could not load this folder.</p>;
  }
  const folder = listing.data.node;
  if (folder.kind !== 'folder') {
    navigate(`/v/${folder.id}`, true);
    return null;
  }

  const space = listing.data.space;
  const reload = () => {
    listing.reload();
    spaces.reload();
    onChange();
    if (q) api.search(q).then((r) => setResults(r.results), () => {});
  };
  const act = async (done: string, fn: () => Promise<unknown>) => {
    try {
      await fn();
      toast(done, 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    reload();
  };
  const chosen = rows.filter((n) => selected.has(n.id));

  // ---- uploads ----

  const runUploads = async (items: Pending[]) => {
    if (!items.length) return;
    if (busy.current) {
      toast('An upload is already running', 'error');
      return;
    }
    const names = new Set(children.map((n) => n.name));
    const clashes = items.filter((i) => !i.dir && names.has(i.file.name.normalize('NFC')));
    let conflict: Conflict = 'rename';
    if (clashes.length) {
      const list = clashes.slice(0, 5).map((i) => i.file.name).join('\n');
      const more = clashes.length > 5 ? `\n…and ${clashes.length - 5} more` : '';
      const replace = await ask.confirm({
        title: clashes.length === 1 ? 'This file already exists' : `${clashes.length} files already exist`,
        message: `${list}${more}\n\nReplace ${clashes.length === 1 ? 'it' : 'them'}, or cancel to keep both (the new copy gets a numbered name)?`,
        confirm: 'Replace',
      });
      if (replace) conflict = 'replace';
    }

    busy.current = true;
    setUploads(items.map((i, key) => ({
      key, name: i.dir ? `${i.dir}/${i.file.name}` : i.file.name, progress: 0, state: 'waiting',
    })));
    const patch = (key: number, change: Partial<UploadRow>) =>
      setUploads((rows) => rows.map((r) => (r.key === key ? { ...r, ...change } : r)));

    // Folders named in the upload are created once and remembered.
    const dirs = new Map<string, Promise<string>>([['', Promise.resolve(folder.id)]]);
    const ensureDir = (path: string): Promise<string> => {
      let known = dirs.get(path);
      if (!known) {
        const cut = path.lastIndexOf('/');
        const name = path.slice(cut + 1);
        known = ensureDir(cut < 0 ? '' : path.slice(0, cut)).then(async (parent) => {
          try {
            return (await api.createFolder(parent, name)).id;
          } catch (err) {
            if (!(err instanceof ApiError) || err.status !== 409) throw err;
            const existing = (await api.describe(mainScope, parent)).children ?? [];
            const match = existing.find((n) => n.kind === 'folder' && n.name === name.normalize('NFC'));
            if (!match) throw err;
            return match.id;
          }
        });
        dirs.set(path, known);
      }
      return known;
    };

    let failed = 0;
    for (const [key, item] of items.entries()) {
      patch(key, { state: 'running' });
      try {
        const parent = await ensureDir(item.dir);
        await upload(parent, item.file.name, item.file, {
          conflict: item.dir ? 'rename' : conflict,
          onProgress: (progress) => patch(key, { progress }),
        });
        patch(key, { state: 'done', progress: 1 });
      } catch (err) {
        failed++;
        patch(key, { state: 'failed', progress: 1, note: errorMessage(err) });
      }
    }
    busy.current = false;
    const ok = items.length - failed;
    if (ok) toast(`Uploaded ${ok} file${ok === 1 ? '' : 's'}`, 'success');
    if (failed) toast(`${failed} upload${failed === 1 ? '' : 's'} failed`, 'error');
    else setTimeout(() => !busy.current && setUploads([]), 3000);
    reload();
  };

  const pick = (list: FileList | null) => {
    void runUploads([...(list ?? [])].map((file) => {
      const rel = file.webkitRelativePath;
      return { file, dir: rel ? rel.slice(0, rel.lastIndexOf('/')) : '' };
    }));
  };

  const onDrop = async (e: DragEvent) => {
    e.preventDefault();
    setDragging(false);
    const entries = [...e.dataTransfer.items].map((i) => i.webkitGetAsEntry?.()).filter((x): x is FileSystemEntry => !!x);
    if (!entries.length) return pick(e.dataTransfer.files);
    const out: Pending[] = [];
    await Promise.all(entries.map((entry) => readEntry(entry, '', out)));
    void runUploads(out);
  };

  // ---- actions ----

  const newFolder = async () => {
    const name = await ask.prompt({ title: 'New folder', label: 'Name', confirm: 'Create' });
    if (name) void act('Folder created', () => api.createFolder(folder.id, name));
  };
  const newMarkdown = async () => {
    let name = await ask.prompt({ title: 'New markdown file', label: 'Name', initial: 'notes.md', confirm: 'Create' });
    if (!name) return;
    if (!/\.[a-z0-9]+$/i.test(name)) name += '.md';
    try {
      const node = await upload(folder.id, name, '', { conflict: 'error' });
      navigate(`/e/${node.id}`);
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };
  const connect = async () => {
    const name = await ask.prompt({ title: 'Connect a service', label: 'Name of the service (it becomes the name of its space)', confirm: 'Create space' });
    if (!name) return;
    try {
      setConnected(await api.createSpace(name, 0));
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    reload();
  };
  const setLimit = async (s: Space) => {
    const answer = await ask.prompt({
      title: `Space of ${s.name}`, label: 'Limit in MB (0 = no limit of its own)',
      initial: String(Math.round(s.quotaBytes / 1024 / 1024)), confirm: 'Save',
    });
    if (answer === null || answer === undefined) return;
    const mb = Number(answer);
    if (!Number.isFinite(mb) || mb < 0) return toast('The limit must be a number of megabytes', 'error');
    void act('Limit saved', () => api.updateSpace(s.id, mb));
  };
  const removeArtifact = async (n: Node) => {
    const ok = await ask.confirm({
      title: `Delete "${n.artifact!.title}"?`,
      message: 'Its address stops working at once, for everyone and every note that points to it. The files go to the trash.',
      confirm: 'Delete artifact', danger: true,
    });
    if (!ok) return;
    setPeek(null);
    void act('Artifact deleted', async () => {
      await api.deleteBundle(n.artifact!.id);
      await api.trash([n.id]);
    });
  };
  const rename = async (n: Node) => {
    const name = await ask.prompt({ title: 'Rename', label: 'New name', initial: n.name, confirm: 'Rename' });
    if (name && name !== n.name) void act('Renamed', () => api.update(n.id, { name }));
  };
  const remove = async (nodes: Node[]) => {
    const what = nodes.length === 1 ? `"${nodes[0].name}"` : `${nodes.length} items`;
    const shared = nodes.some((n) => n.shares > 0);
    const ok = await ask.confirm({
      title: `Move ${what} to the trash?`,
      message: `You can restore ${nodes.length === 1 ? 'it' : 'them'} from the trash.${shared ? '\nShare links to it stop working while it is there.' : ''}`,
      confirm: 'Move to trash',
      danger: true,
    });
    if (!ok) return;
    setSelected(new Set());
    void act('Moved to trash', () => api.trash(nodes.map((n) => n.id)));
  };

  const itemsFor = (n: Node): MenuItem[] => [
    { label: 'Open', icon: 'eye', onSelect: () => navigate(hrefOf(n)) },
    ...(n.kind === 'file' && isEditable(n.name) ? [{ label: 'Edit', icon: 'edit' as const, onSelect: () => navigate(`/e/${n.id}`) }] : []),
    { label: n.shares ? 'Manage share links' : 'Share…', icon: 'link', onSelect: () => setSharing(n) },
    {
      label: n.kind === 'folder' ? 'Download as zip' : 'Download', icon: 'download',
      onSelect: () => { location.href = n.kind === 'folder' ? archiveUrl(mainScope, [n.id]) : contentUrl(mainScope, n.id, true); },
    },
    { label: 'Rename', icon: 'edit', onSelect: () => void rename(n) },
    { label: 'Move…', icon: 'move', onSelect: () => setMoving([n]) },
    { label: 'Move to trash', icon: 'trash', danger: true, onSelect: () => void remove([n]) },
  ];
  const openMenu = (e: MouseEvent, n: Node, atPointer: boolean) => {
    e.preventDefault();
    const r = e.currentTarget.getBoundingClientRect();
    setMenu(atPointer ? { x: e.clientX, y: e.clientY, items: itemsFor(n) } : { x: r.right - 200, y: r.bottom + 4, items: itemsFor(n) });
  };

  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const allSelected = rows.length > 0 && chosen.length === rows.length;
  const sortBy = (by: Sort) => setSort((s) => ({ by, desc: s.by === by ? !s.desc : by !== 'name' }));
  const arrow = (by: Sort) => (sort.by === by && !results ? (sort.desc ? ' ↓' : ' ↑') : '');
  const setViewMode = (v: View) => {
    setView(v);
    localStorage.setItem('ss-view', v);
  };

  const artifactCount = children.filter((n) => n.artifact).length;
  const folderCount = children.filter((n) => n.kind === 'folder').length - artifactCount;
  const fileCount = children.length - folderCount - artifactCount;
  const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;
  const summary = children.length === 0
    ? 'Empty'
    : [artifactCount && plural(artifactCount, 'artifact'), folderCount && plural(folderCount, 'folder'), fileCount && plural(fileCount, 'file'),
        fileCount && formatSize(children.reduce((sum, n) => sum + n.size, 0))].filter(Boolean).join(' · ');
  // On a wide screen a click on a file shows it beside the list; opening it
  // is one more click. Narrow screens have no room and go straight there.
  const peeked = rows.find((n) => n.id === peek) ?? null;
  const peekOr = (e: MouseEvent, n: Node) => {
    if ((n.kind !== 'file' && !n.artifact) || e.metaKey || e.ctrlKey || e.shiftKey || !window.matchMedia('(min-width: 1000px)').matches) return;
    e.preventDefault();
    setPeek(n.id);
  };

  const sharedMark = (n: Node) =>
    n.shares > 0 && (
      <button className="shared-mark" title={`${n.shares} share link${n.shares === 1 ? '' : 's'}`} onClick={() => setSharing(n)}>
        <Icon name="link" size={14} />
      </button>
    );

  return (
    <div
      className={`page${dragging ? ' dragging' : ''}`}
      onDragOver={(e) => {
        e.preventDefault();
        setDragging(true);
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as globalThis.Node | null) && setDragging(false)}
      onDrop={onDrop}
    >
      <label className="search big">
        <Icon name="search" />
        <input type="search" placeholder="Search all files" aria-label="Search all files" value={query} onChange={(e) => setQuery(e.target.value)} />
      </label>

      {chosen.length > 0 ? (
        <div className="bar selection">
          <button className="icon-btn" onClick={() => setSelected(new Set())} aria-label="Clear selection"><Icon name="x" /></button>
          <strong>{chosen.length} selected</strong>
          <span className="grow" />
          <a className="btn" href={archiveUrl(mainScope, chosen.map((n) => n.id))}><Icon name="download" /> Download</a>
          <button className="btn" onClick={() => setMoving(chosen)}><Icon name="move" /> Move</button>
          <button className="btn danger" onClick={() => void remove(chosen)}><Icon name="trash" /> Delete</button>
        </div>
      ) : (
        <div className="bar">
          <nav className="breadcrumb path" aria-label="Folder path">
            {listing.data.path.map((c, i, all) => {
              const label = c.id === 'root' ? 'Files' : c.name;
              return i === all.length - 1 ? (
                <h1 key={c.id}>{label}{sharedMark(folder)}</h1>
              ) : (
                <span key={c.id} className="crumb">
                  <Link to={folderHref(c.id)}>{label}</Link>
                  <span className="sep">/</span>
                </span>
              );
            })}
          </nav>
          <span className="grow" />
          <div className="segmented" role="group" aria-label="View">
            <button className={view === 'list' ? 'on' : ''} onClick={() => setViewMode('list')} aria-label="List view"><Icon name="list" /></button>
            <button className={view === 'grid' ? 'on' : ''} onClick={() => setViewMode('grid')} aria-label="Grid view"><Icon name="grid" /></button>
          </div>
          {space && <span className="space-note">Filled by {space.name}. Here you look and delete.</span>}
          {space && <button className="btn" onClick={() => void setLimit(space)}>Space settings</button>}
          {!space && <MenuButton className="btn" label="Create" items={[
            { label: 'New folder', icon: 'folder', onSelect: () => void newFolder() },
            { label: 'New markdown file', icon: 'edit', onSelect: () => void newMarkdown() },
            { label: 'Upload a folder', icon: 'upload', onSelect: () => dirInput.current?.click() },
          ]}>
            <Icon name="plus" /> New
          </MenuButton>}
          {!space && <button className="btn primary" onClick={() => fileInput.current?.click()}>
            <Icon name="upload" /> Upload
          </button>}
        </div>
      )}
      <input ref={fileInput} type="file" multiple hidden onChange={(e) => { pick(e.target.files); e.target.value = ''; }} />
      <input ref={dirInput} type="file" hidden onChange={(e) => { pick(e.target.files); e.target.value = ''; }}
        {...({ webkitdirectory: '' } as object)} />

      <div className="split">
      <div className="split-main">
      {folder.id === 'root' && !q && (spaces.data?.length ?? 0) > 0 && <p className="section-label">My files</p>}
      {rows.length === 0 ? (
        q ? (
          <EmptyState icon="search" title="No matches">Nothing in your files has "{q}" in its name.</EmptyState>
        ) : (
          <EmptyState icon="upload" title="This folder is empty">Drop files here, or use Upload.</EmptyState>
        )
      ) : view === 'list' ? (
        <table className="files">
          <thead>
            <tr>
              <th className="check">
                <input type="checkbox" aria-label="Select all" checked={allSelected}
                  onChange={() => setSelected(allSelected ? new Set() : new Set(rows.map((n) => n.id)))} />
              </th>
              <th><button onClick={() => sortBy('name')}>Name{arrow('name')}</button></th>
              <th className="num"><button onClick={() => sortBy('size')}>Size{arrow('size')}</button></th>
              <th className="date"><button onClick={() => sortBy('updatedAt')}>Modified{arrow('updatedAt')}</button></th>
              <th className="actions" />
            </tr>
          </thead>
          <tbody>
            {rows.map((n) => (
              <tr key={n.id} className={`${selected.has(n.id) ? 'selected' : ''}${peek === n.id ? ' peeked' : ''}`} onContextMenu={(e) => openMenu(e, n, true)}>
                <td className="check">
                  <input type="checkbox" aria-label={`Select ${n.name}`} checked={selected.has(n.id)} onChange={() => toggle(n.id)} />
                </td>
                <td className="name">
                  <div className="name-cell">
                  <Link to={hrefOf(n)} className="name-link" onClick={(e) => peekOr(e, n)}>
                    {n.artifact ? <span className="artifact-icon"><Icon name="box" size={18} /></span> : <FileIcon node={n} thumb={contentUrl(mainScope, n.id)} />}
                    <span className="name-text">
                      <span className={n.artifact ? 'artifact-title' : ''}>{n.artifact?.title ?? n.name}</span>
                      {n.artifact?.description && <span className="sub one-line">{n.artifact.description}</span>}
                      {n.artifact && (
                        <span className="artifact-values">
                          <span className="mono">{n.name}</span>
                          {valuesOf(n.artifact).slice(0, 3).map(([k, v]) => <span key={k}><b>{String(v)}</b> {k}</span>)}
                        </span>
                      )}
                      {n.location !== undefined && <span className="sub">in {n.location === '/' ? 'My files' : n.location}</span>}
                    </span>
                  </Link>
                  {sharedMark(n)}
                  {n.sealedAt && !n.artifact && <span className="sealed-mark" title="Sealed: its content can no longer change">Sealed</span>}
                  </div>
                </td>
                <td className="num">{n.kind === 'file' ? formatSize(n.size) : n.artifact ? formatSize(n.artifact.bytes) : '—'}</td>
                <td className="date">{formatDate(n.updatedAt)}</td>
                <td className="actions">
                  <button className="icon-btn" aria-label={`Actions for ${n.name}`} onClick={(e) => openMenu(e, n, false)}><Icon name="more" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <div className="grid">
          {rows.map((n) => (
            <div key={n.id} className={`tile${selected.has(n.id) ? ' selected' : ''}`} onContextMenu={(e) => openMenu(e, n, true)}>
              <input type="checkbox" className="tile-check" aria-label={`Select ${n.name}`} checked={selected.has(n.id)} onChange={() => toggle(n.id)} />
              <button className="icon-btn tile-more" aria-label={`Actions for ${n.name}`} onClick={(e) => openMenu(e, n, false)}><Icon name="more" /></button>
              <Link to={hrefOf(n)} className="tile-link" onClick={(e) => peekOr(e, n)}>
                <FileIcon node={n} thumb={contentUrl(mainScope, n.id)} large />
                <span className="tile-name">{n.name}</span>
                <span className="sub">{n.kind === 'file' ? formatSize(n.size) : 'Folder'}{n.shares > 0 && ' · shared'}</span>
              </Link>
            </div>
          ))}
        </div>
      )}

      {folder.id === 'root' && !q && (
        <section className="spaces">
          <div className="spaces-head">
            <p className="section-label">Connected services</p>
            <span className="sub">What a service keeps in its own space. It never mixes with your files.</span>
            <span className="grow" />
            <button className="btn small" onClick={() => void connect()}><Icon name="plus" size={15} /> Connect a service</button>
          </div>
          {connected?.token && (
            <div className="space-token">
              <p><strong>{connected.name}</strong> has a space. Give the service this token; it is shown only now.</p>
              <div className="space-token-row">
                <code>{connected.token}</code>
                <button className="btn small" onClick={() => void copyLink(connected.token!)}><Icon name="copy" size={15} /> Copy</button>
                <button className="btn small" onClick={() => setConnected(null)}>Done</button>
              </div>
              <p className="sub">It reads, freezes and accepts uploads inside "{connected.name}" only.</p>
            </div>
          )}
          {(spaces.data ?? []).map((s) => (
            <Link key={s.id} to={folderHref(s.rootId)} className="space-row">
              <span className="space-mark">{s.name.slice(0, 1).toUpperCase()}</span>
              <span className="name-text">
                <strong>{s.name}</strong>
                <span className="sub">{s.artifacts === 1 ? '1 artifact' : `${s.artifacts} artifacts`}</span>
              </span>
              <span className="space-use">
                {formatSize(s.usedBytes)}{s.quotaBytes > 0 && ` / ${formatSize(s.quotaBytes)}`}
                {s.quotaBytes > 0 && <span className="meter"><span style={{ width: `${Math.min(100, (s.usedBytes / s.quotaBytes) * 100)}%` }} /></span>}
              </span>
              <span className="space-date">{s.lastActivity ? formatDate(s.lastActivity) : ''}</span>
            </Link>
          ))}
          {spaces.data?.length === 0 && !connected && <p className="sub spaces-empty">No service is connected yet.</p>}
        </section>
      )}
      </div>
      {peeked && (peeked.artifact
        ? <ArtifactPeek node={peeked} artifact={peeked.artifact} onClose={() => setPeek(null)} onDelete={() => void removeArtifact(peeked)} />
        : <Peek node={peeked} onClose={() => setPeek(null)} onShare={() => setSharing(peeked)} />
      )}
      </div>
      <p className="foot-line">{q ? `${rows.length} result${rows.length === 1 ? '' : 's'} for "${q}"` : summary}</p>

      {dragging && <div className="drop-hint"><Icon name="upload" size={28} /> Drop to upload into "{folder.id === 'root' ? 'My files' : folder.name}"</div>}

      {uploads.length > 0 && (
        <aside className="uploads" aria-label="Uploads">
          <header>
            <strong>Uploads</strong>
            {!busy.current && <button className="icon-btn" onClick={() => setUploads([])} aria-label="Dismiss"><Icon name="x" /></button>}
          </header>
          <ul>
            {uploads.map((u) => (
              <li key={u.key} className={u.state}>
                <div className="upload-line">
                  <span className="upload-name">{u.name}</span>
                  <span className="upload-state">
                    {u.state === 'waiting' ? 'Waiting' : u.state === 'done' ? 'Done' : u.state === 'failed' ? 'Failed' : `${Math.round(u.progress * 100)}%`}
                  </span>
                </div>
                <div className="progress"><span style={{ width: `${u.progress * 100}%` }} /></div>
                {u.note && <p className="error small">{u.note}</p>}
              </li>
            ))}
          </ul>
        </aside>
      )}

      {menu && <Menu {...menu} onClose={() => setMenu(null)} />}
      {sharing && <ShareDialog node={sharing} onClose={() => { setSharing(null); reload(); }} />}
      {moving && (
        <MoveDialog
          nodes={moving}
          start={folder.id}
          onClose={() => setMoving(null)}
          onMoved={() => {
            setMoving(null);
            setSelected(new Set());
            reload();
          }}
        />
      )}
    </div>
  );
}

/** Walks a dropped file or folder, collecting files with their folder path. */
async function readEntry(entry: FileSystemEntry, dir: string, out: Pending[]): Promise<void> {
  if (entry.isFile) {
    const file = await new Promise<File>((res, rej) => (entry as FileSystemFileEntry).file(res, rej));
    out.push({ file, dir });
    return;
  }
  const reader = (entry as FileSystemDirectoryEntry).createReader();
  const path = dir ? `${dir}/${entry.name}` : entry.name;
  for (;;) {
    // readEntries hands back the folder in batches; empty means done.
    const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej));
    if (!batch.length) return;
    await Promise.all(batch.map((child) => readEntry(child, path, out)));
  }
}

/** The selected file beside the list: what it is, its links, what to do with it. */
function ArtifactPeek({ node, artifact, onClose, onDelete }: { node: Node; artifact: Artifact; onClose: () => void; onDelete: () => void }) {
  return (
    <aside className="peek" aria-label="Selected artifact">
      <div className="peek-head">
        <span className="artifact-kind"><Icon name="box" size={16} /> Artifact · never changes</span>
        <button className="icon-btn" onClick={onClose} aria-label="Close details"><Icon name="x" /></button>
      </div>
      <div>
        <strong className="artifact-peek-title">{artifact.title}</strong>
        {artifact.description && <p className="artifact-peek-desc">{artifact.description}</p>}
      </div>
      <dl className="facts">
        {valuesOf(artifact).map(([k, v]) => <Fragment key={k}><dt>{k}</dt><dd>{String(v)}</dd></Fragment>)}
        <dt>Files</dt><dd>{artifact.files} · {formatSize(artifact.bytes)}</dd>
        <dt>Stored</dt><dd>{new Date(artifact.createdAt).toLocaleString()}</dd>
        <dt>Folder</dt><dd>{node.name}</dd>
      </dl>
      <div className="peek-shares">
        <p className="label">Address</p>
        <button className="share-chip" onClick={() => void copyLink(artifact.url)} title="Copy address">
          <span>/a/{artifact.id.slice(0, 14)}…</span>
          <Icon name="copy" size={14} />
        </button>
        <p className="sub">Anyone with this address can read it.</p>
      </div>
      <div className="peek-actions">
        <Link to={`/a/${artifact.id}`} className="btn primary">Open</Link>
        <Link to={folderHref(node.id)} className="btn">Files</Link>
        <a className="btn" href={archiveUrl(mainScope, [node.id])}><Icon name="download" /> Download</a>
      </div>
      <button className="btn danger" onClick={onDelete}><Icon name="trash" /> Delete artifact</button>
    </aside>
  );
}

function Peek({ node, onClose, onShare }: { node: Node; onClose: () => void; onShare: () => void }) {
  const shares = useLoad(
    () => (node.shares ? api.listShares().then((r) => r.shares.filter((s) => s.nodeId === node.id)) : Promise.resolve([])),
    [node.id, node.shares],
  );
  const image = kindOf(node.name) === 'image' && node.size <= 20 * 1024 * 1024;
  return (
    <aside className="peek" aria-label="Selected file">
      <div className="peek-head">
        <strong className="peek-name">{node.name}</strong>
        <button className="icon-btn" onClick={onClose} aria-label="Close details"><Icon name="x" /></button>
      </div>
      <div className="peek-thumb">
        {image ? <img src={contentUrl(mainScope, node.id)} alt="" /> : <FileIcon node={node} large />}
      </div>
      <dl className="facts">
        <dt>Kind</dt><dd>{kindLabel(node.name)}</dd>
        <dt>Size</dt><dd>{formatSize(node.size)}</dd>
        <dt>Modified</dt><dd>{new Date(node.updatedAt).toLocaleString()}</dd>
        {node.sealedAt && <><dt>Sealed</dt><dd>{new Date(node.sealedAt).toLocaleString()}</dd></>}
        {node.sha256 && <><dt>SHA-256</dt><dd title={node.sha256}>{node.sha256.slice(0, 8)}…{node.sha256.slice(-4)}</dd></>}
      </dl>
      <div className="peek-shares">
        <p className="label">Share links</p>
        {(shares.data ?? []).map((s) => (
          <div key={s.token} className={s.expired ? 'dim' : ''}>
            <button className="share-chip" onClick={() => void copyLink(sharePageUrl(s.token))} title="Copy link">
              <span>/s/{s.token.length > 22 ? `${s.token.slice(0, 12)}…` : s.token}</span>
              <Icon name="copy" size={14} />
            </button>
            <p className="sub">{describeShare(s)}</p>
          </div>
        ))}
        {!node.shares && <p className="sub">Not shared. Only you can see this file.</p>}
        <button className="btn small" onClick={onShare}><Icon name="link" /> {node.shares ? 'Manage links' : 'Share'}</button>
      </div>
      <div className="peek-actions">
        <Link to={`/v/${node.id}`} className="btn">Open</Link>
        {isEditable(node.name) && <Link to={`/e/${node.id}`} className="btn">Edit</Link>}
        <a className="btn primary" href={contentUrl(mainScope, node.id, true)}><Icon name="download" /> Download</a>
      </div>
    </aside>
  );
}
