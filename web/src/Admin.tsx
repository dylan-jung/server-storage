import { api, sharePageUrl, type Node, type Share } from './api';
import { copyLink, describeShare } from './dialogs';
import { ask, EmptyState, FileIcon, Icon, Link, toast, useLoad } from './ui';
import { errorMessage, formatDate, formatSize } from './util';

export function TrashPage({ onChange }: { onChange: () => void }) {
  const trash = useLoad(api.listTrash, []);
  const items = trash.data?.items ?? [];
  const act = async (done: string, fn: () => Promise<unknown>) => {
    try {
      await fn();
      toast(done, 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    trash.reload();
    onChange();
  };
  const purge = async (n: Node) => {
    const ok = await ask.confirm({
      title: `Delete "${n.name}" forever?`,
      message: 'This cannot be undone.',
      confirm: 'Delete forever',
      danger: true,
    });
    if (ok) void act('Deleted', () => api.purge(n.id));
  };
  const empty = async () => {
    const ok = await ask.confirm({
      title: 'Empty the trash?',
      message: `${items.length} item${items.length === 1 ? '' : 's'} will be deleted forever. This cannot be undone.`,
      confirm: 'Empty trash',
      danger: true,
    });
    if (ok) void act('Trash emptied', api.emptyTrash);
  };

  return (
    <div className="page">
      <header className="page-head">
        <h1>Trash</h1>
        {items.length > 0 && <button className="btn danger" onClick={() => void empty()}><Icon name="trash" /> Empty trash</button>}
      </header>
      <p className="meta-line muted">Items here are deleted for good after the retention period (30 days unless configured otherwise).</p>
      {trash.data && items.length === 0 ? (
        <EmptyState icon="trash" title="The trash is empty" />
      ) : (
        <table className="files">
          <thead>
            <tr><th>Name</th><th className="num">Size</th><th className="date">Deleted</th><th className="actions wide" /></tr>
          </thead>
          <tbody>
            {items.map((n) => (
              <tr key={n.id}>
                <td className="name"><span className="name-link"><FileIcon node={n} /><span className="name-text"><span>{n.name}</span></span></span></td>
                <td className="num">{n.kind === 'file' ? formatSize(n.size) : '—'}</td>
                <td className="date">{formatDate(n.trashedAt ?? 0)}</td>
                <td className="actions wide">
                  <button className="btn small" onClick={() => void act('Restored', () => api.restore(n.id))}><Icon name="restore" size={15} /> Restore</button>
                  <button className="icon-btn danger" aria-label={`Delete ${n.name} forever`} onClick={() => void purge(n)}><Icon name="trash" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

/** Every link that lets someone in, in one place. */
export function SharesPage() {
  const shares = useLoad(api.listShares, []);
  const items = shares.data?.shares ?? [];

  const revoke = async (s: Share) => {
    const ok = await ask.confirm({
      title: 'Revoke this link?',
      message: 'People who have it will lose access right away.',
      confirm: 'Revoke',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.revokeShare(s.token);
      toast('Link revoked', 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    shares.reload();
  };

  return (
    <div className="page">
      <header className="page-head"><h1>Shared links</h1></header>
      <p className="meta-line muted">Nothing is visible to others unless it has a link listed here.</p>
      {shares.data && items.length === 0 ? (
        <EmptyState icon="link" title="Nothing is shared">Open a file or folder's menu and choose Share to create a link.</EmptyState>
      ) : (
        <table className="files">
          <thead>
            <tr><th>Item</th><th>Link</th><th className="date">Created</th><th className="actions wide" /></tr>
          </thead>
          <tbody>
            {items.map((s) => (
              <tr key={s.token} className={s.expired ? 'dim' : ''}>
                <td className="name">
                  <Link to={s.nodeKind === 'folder' ? (s.nodeId === 'root' ? '/' : `/f/${s.nodeId}`) : `/v/${s.nodeId}`} className="name-link">
                    <span className={`file-icon kind-${s.nodeKind === 'folder' ? 'folder' : 'other'}`}>
                      <Icon name={s.nodeKind === 'folder' ? 'folder' : 'files'} />
                    </span>
                    <span className="name-text"><span>{s.nodeName || 'My files'}</span></span>
                  </Link>
                </td>
                <td>
                  <span className="name-text">
                    <span className="mono">/s/{s.token.length > 24 ? `${s.token.slice(0, 10)}…` : s.token}</span>
                    <span className="sub">{describeShare(s)}</span>
                  </span>
                </td>
                <td className="date">{formatDate(s.createdAt)}</td>
                <td className="actions wide">
                  <button className="btn small" onClick={() => void copyLink(sharePageUrl(s.token))}><Icon name="copy" size={15} /> Copy</button>
                  <button className="icon-btn danger" aria-label="Revoke link" onClick={() => void revoke(s)}><Icon name="trash" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
