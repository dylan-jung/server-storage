import { useState, type FormEvent, type ReactNode } from 'react';
import { api, archiveUrl, contentUrl, shareScope, ApiError, type Node, type Scope } from './api';
import { Preview } from './Preview';
import { EmptyState, FileIcon, Icon, Link, toast, useLoad } from './ui';
import { errorMessage, formatDate, formatSize, kindOf } from './util';

/**
 * What a visitor with a share link sees. It is deliberately not the admin's
 * app: no sidebar, no management, just the shared thing and a way to get it.
 */
export function SharePage({ token, view, id }: { token: string; view?: 'f' | 'v'; id?: string }) {
  const info = useLoad(() => api.shareInfo(token), [token]);
  const scope = shareScope(token);

  if (info.loading && !info.data) return <Frame><p className="page-note muted">Loading…</p></Frame>;
  if (!info.data) {
    const gone = info.error instanceof ApiError && info.error.status === 404;
    return (
      <Frame>
        <EmptyState icon="link" title={gone ? 'This link is not available' : 'Could not load this link'}>
          {gone ? 'It may have expired or been turned off by its owner.' : 'Check your connection and try again.'}
        </EmptyState>
      </Frame>
    );
  }
  if (!info.data.unlocked || !info.data.node) {
    return <Frame><Unlock token={token} onDone={info.reload} /></Frame>;
  }
  const root = info.data.node;
  const target = id ?? root.id;
  const asFile = view === 'v' || (!view && root.kind === 'file');
  return (
    <Frame expiresAt={info.data.expiresAt}>
      {asFile ? <SharedFile scope={scope} id={target} rootId={root.id} /> : <SharedFolder scope={scope} id={target} rootId={root.id} />}
    </Frame>
  );
}

function Frame({ children, expiresAt }: { children: ReactNode; expiresAt?: number }) {
  return (
    <div className="share">
      <header className="share-top">
        <span className="brand">
          storage<span>/</span>
        </span>
        <span className="muted small">
          Shared with you{expiresAt ? ` · available until ${new Date(expiresAt).toLocaleString()}` : ''}
        </span>
      </header>
      <main className="share-main">{children}</main>
    </div>
  );
}

function Unlock({ token, onDone }: { token: string; onDone: () => void }) {
  const [password, setPassword] = useState('');
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await api.unlockShare(token, password);
      onDone();
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };
  return (
    <form onSubmit={submit} className="auth-card form">
      <h1>This link needs a password</h1>
      <label className="field">
        <span>Password</span>
        <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />
      </label>
      <button className="btn primary block">Open</button>
    </form>
  );
}

const pageOf = (scope: Scope, n: Node, rootId: string) =>
  n.id === rootId ? scope.pages : `${scope.pages}/${n.kind === 'folder' ? 'f' : 'v'}/${n.id}`;

function Crumbs({ scope, path, rootId }: { scope: Scope; path: { id: string; name: string }[]; rootId: string }) {
  if (path.length < 2) return null;
  return (
    <nav className="breadcrumb small" aria-label="Folder path">
      {path.slice(0, -1).map((c) => (
        <span key={c.id} className="crumb">
          <Link to={c.id === rootId ? scope.pages : `${scope.pages}/f/${c.id}`}>{c.name || 'Files'}</Link>
          <span className="sep">/</span>
        </span>
      ))}
    </nav>
  );
}

function SharedFolder({ scope, id, rootId }: { scope: Scope; id: string; rootId: string }) {
  const listing = useLoad(() => api.describe(scope, id), [scope.api, id]);
  if (listing.loading && !listing.data) return <p className="page-note muted">Loading…</p>;
  if (!listing.data) return <EmptyState icon="search" title="Nothing here">This item is not part of what was shared.</EmptyState>;
  const folder = listing.data.node;
  if (folder.kind !== 'folder') return <SharedFile scope={scope} id={id} rootId={rootId} />;
  const children = listing.data.children ?? [];
  const total = children.reduce((sum, n) => sum + n.size, 0);

  return (
    <>
      <Crumbs scope={scope} path={listing.data.path} rootId={rootId} />
      <header className="share-head">
        <div>
          <h1>{folder.name || 'Files'}</h1>
          <p className="muted">{children.length} item{children.length === 1 ? '' : 's'}{total > 0 && ` · ${formatSize(total)}`}</p>
        </div>
        {children.length > 0 && (
          <a className="btn primary" href={archiveUrl(scope, [folder.id])}><Icon name="download" /> Download all</a>
        )}
      </header>
      {children.length === 0 ? (
        <EmptyState icon="folder" title="This folder is empty" />
      ) : (
        <ul className="share-files">
          {children.map((n) => (
            <li key={n.id}>
              <Link to={pageOf(scope, n, rootId)} className="name-link">
                <FileIcon node={n} thumb={contentUrl(scope, n.id)} />
                <span className="name-text">
                  <span>{n.name}</span>
                  <span className="sub">{n.kind === 'file' ? `${formatSize(n.size)} · ` : ''}{formatDate(n.updatedAt)}</span>
                </span>
              </Link>
              <a className="icon-btn" aria-label={`Download ${n.name}`}
                href={n.kind === 'folder' ? archiveUrl(scope, [n.id]) : contentUrl(scope, n.id, true)}>
                <Icon name="download" />
              </a>
            </li>
          ))}
        </ul>
      )}
    </>
  );
}

function SharedFile({ scope, id, rootId }: { scope: Scope; id: string; rootId: string }) {
  const loaded = useLoad(async () => {
    const listing = await api.describe(scope, id);
    let siblings: Node[] = [];
    if (kindOf(listing.node.name) === 'markdown' && listing.path.length > 1) {
      siblings = (await api.describe(scope, listing.node.parentId).catch(() => null))?.children ?? [];
    }
    return { listing, siblings };
  }, [scope.api, id]);

  if (loaded.loading && !loaded.data) return <p className="page-note muted">Loading…</p>;
  if (!loaded.data) return <EmptyState icon="search" title="Nothing here">This item is not part of what was shared.</EmptyState>;
  const { listing, siblings } = loaded.data;
  const node = listing.node;

  return (
    <>
      <Crumbs scope={scope} path={listing.path} rootId={rootId} />
      <header className="share-head">
        <div>
          <h1>{node.name}</h1>
          <p className="muted">{formatSize(node.size)} · {formatDate(node.updatedAt)}</p>
        </div>
        <a className="btn primary" href={contentUrl(scope, node.id, true)}><Icon name="download" /> Download</a>
      </header>
      <Preview scope={scope} node={node} siblings={siblings} />
    </>
  );
}
