import { useState } from 'react';
import { api, contentUrl, mainScope, ApiError, type Node } from './api';
import { NotFound } from './App';
import { ShareDialog } from './dialogs';
import { Preview } from './Preview';
import { Icon, Link, useLoad } from './ui';
import { formatSize, isEditable, kindOf } from './util';

/** The admin's view of one file: preview, facts and actions. */
export function FileView({ id }: { id: string }) {
  const [sharing, setSharing] = useState(false);
  const loaded = useLoad(async () => {
    const listing = await api.describe(mainScope, id);
    // Siblings let a markdown file show the images next to it.
    let siblings: Node[] = [];
    if (kindOf(listing.node.name) === 'markdown') {
      siblings = (await api.describe(mainScope, listing.node.parentId).catch(() => null))?.children ?? [];
    }
    return { listing, siblings };
  }, [id]);

  if (loaded.loading && !loaded.data) return <p className="page-note muted">Loading…</p>;
  if (!loaded.data) {
    return loaded.error instanceof ApiError && loaded.error.status === 404
      ? <NotFound />
      : <p className="page-note error">Could not load this file.</p>;
  }
  const { listing, siblings } = loaded.data;
  const node = listing.node;
  if (node.kind === 'folder') return <NotFound />;
  const crumbs = listing.path.slice(0, -1);

  return (
    <div className="page">
      <header className="page-head">
        <nav className="breadcrumb" aria-label="Folder path">
          {crumbs.map((c) => (
            <span key={c.id} className="crumb">
              <Link to={c.id === 'root' ? '/' : `/f/${c.id}`}>{c.id === 'root' ? 'My files' : c.name}</Link>
              <span className="sep">/</span>
            </span>
          ))}
          <h1>{node.name}</h1>
        </nav>
        <div className="head-actions">
          {isEditable(node.name) && <Link to={`/e/${node.id}`} className="btn"><Icon name="edit" /> Edit</Link>}
          <button className="btn" onClick={() => setSharing(true)}>
            <Icon name="link" /> {node.shares ? `Shared (${node.shares})` : 'Share'}
          </button>
          <a className="btn primary" href={contentUrl(mainScope, node.id, true)}><Icon name="download" /> Download</a>
        </div>
      </header>
      <p className="meta-line muted">
        {formatSize(node.size)} · modified {new Date(node.updatedAt).toLocaleString()}
        {node.contentType && <> · {node.contentType.split(';')[0]}</>}
      </p>
      <Preview scope={mainScope} node={node} siblings={siblings} />
      {sharing && <ShareDialog node={node} onClose={() => { setSharing(false); loaded.reload(); }} />}
    </div>
  );
}
