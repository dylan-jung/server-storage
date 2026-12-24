import { useState, type FormEvent } from 'react';
import { api, mainScope, sharePageUrl, shareRawUrl, type Node, type Share } from './api';
import { Qr } from './Preview';
import { ask, Dialog, Icon, toast, useLoad } from './ui';
import { copyText, errorMessage } from './util';

export async function copyLink(url: string) {
  toast((await copyText(url)) ? 'Link copied' : 'Could not copy', 'success');
}

export const describeShare = (s: Share) =>
  [
    s.protected ? 'password' : 'anyone with the link',
    s.expired ? 'expired' : s.expiresAt ? `until ${new Date(s.expiresAt).toLocaleDateString()}` : 'no expiry',
    `${s.downloads} download${s.downloads === 1 ? '' : 's'}`,
  ].join(' · ');

/** Everything about sharing one item: its links, and making a new one. */
export function ShareDialog({ node, onClose }: { node: Node; onClose: () => void }) {
  const all = useLoad(api.listShares, []);
  const links = (all.data?.shares ?? []).filter((s) => s.nodeId === node.id);
  const [creating, setCreating] = useState(false);
  const [slug, setSlug] = useState('');
  const [password, setPassword] = useState('');
  const [hours, setHours] = useState(0);
  const [shown, setShown] = useState<string | null>(null);

  // With no links yet, go straight to the form.
  const showForm = creating || (all.data !== undefined && links.length === 0);

  const create = async (e: FormEvent) => {
    e.preventDefault();
    try {
      const share = await api.createShare({ nodeId: node.id, slug: slug.trim(), password, expiresInHours: hours });
      setCreating(false);
      setSlug('');
      setPassword('');
      setHours(0);
      setShown(share.token);
      all.reload();
      void copyLink(sharePageUrl(share.token));
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };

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
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    all.reload();
  };

  return (
    <Dialog title={`Share "${node.name || 'My files'}"`} onClose={onClose} wide>
      {links.length > 0 && (
        <ul className="share-list">
          {links.map((s) => {
            const url = sharePageUrl(s.token);
            return (
              <li key={s.token} className={s.expired ? 'expired' : ''}>
                <div className="share-row">
                  <div className="share-text">
                    <a href={url} target="_blank" rel="noreferrer" className="share-url">{url}</a>
                    <span className="sub">{describeShare(s)}</span>
                  </div>
                  <button className="btn small" onClick={() => void copyLink(url)}><Icon name="copy" size={15} /> Copy</button>
                  <button className="btn small" onClick={() => setShown(shown === s.token ? null : s.token)}>
                    {shown === s.token ? 'Hide' : 'More'}
                  </button>
                  <button className="icon-btn danger" aria-label="Revoke link" onClick={() => void revoke(s)}><Icon name="trash" /></button>
                </div>
                {shown === s.token && (
                  <div className="share-more">
                    <Qr text={url} size={120} />
                    <div className="share-more-text">
                      {node.kind === 'file' ? (
                        <>
                          <p className="sub">Direct file address, for embedding an image or using with curl:</p>
                          <button className="link-btn" onClick={() => void copyLink(shareRawUrl(s.token))}>{shareRawUrl(s.token)}</button>
                        </>
                      ) : (
                        <>
                          <p className="sub">Files inside are also reachable by path:</p>
                          <code>{shareRawUrl(s.token)}/&lt;path/to/file&gt;</code>
                        </>
                      )}
                      {s.protected && <p className="sub">Direct addresses work only after the password was entered in that browser.</p>}
                    </div>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}

      {showForm ? (
        <form className="form share-form" onSubmit={create}>
          <p className="muted">
            Anyone with the link can view and download {node.kind === 'folder' ? 'this folder and everything in it' : 'this file'} without an account.
          </p>
          <div className="form-row">
            <label className="field">
              <span>Expires</span>
              <select className="input" value={hours} onChange={(e) => setHours(Number(e.target.value))}>
                <option value={0}>Never</option>
                <option value={1}>In 1 hour</option>
                <option value={24}>In 1 day</option>
                <option value={168}>In 7 days</option>
                <option value={720}>In 30 days</option>
              </select>
            </label>
            <label className="field">
              <span>Password (optional)</span>
              <input className="input" autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} />
            </label>
          </div>
          <label className="field">
            <span>Custom address (optional)</span>
            <span className="input-prefix">
              <span>{location.host}/s/</span>
              <input className="input" placeholder="random" autoComplete="off" spellCheck={false} value={slug}
                onChange={(e) => setSlug(e.target.value.toLowerCase())} pattern="[a-z0-9][a-z0-9\-]{2,63}"
                title="3 to 64 lowercase letters, digits or dashes" />
            </span>
            <span className="sub">A custom address is easy to guess. Leave it empty for a private, random link.</span>
          </label>
          <div className="dialog-actions">
            {links.length > 0 && <button type="button" className="btn" onClick={() => setCreating(false)}>Cancel</button>}
            <button className="btn primary"><Icon name="link" /> Create link</button>
          </div>
        </form>
      ) : (
        all.data && (
          <div className="dialog-actions">
            <button className="btn" onClick={() => setCreating(true)}><Icon name="plus" /> New link</button>
            <button className="btn primary" onClick={onClose}>Done</button>
          </div>
        )
      )}
    </Dialog>
  );
}

/** Picks a destination folder by walking the tree. */
export function MoveDialog(props: { nodes: Node[]; start: string; onClose: () => void; onMoved: () => void }) {
  const [at, setAt] = useState(props.start);
  const here = useLoad(() => api.describe(mainScope, at), [at]);
  const moving = new Set(props.nodes.map((n) => n.id));
  const folders = (here.data?.children ?? []).filter((n) => n.kind === 'folder' && !moving.has(n.id));
  const label = (id: string, name: string) => (id === 'root' ? 'My files' : name);

  const move = async () => {
    try {
      for (const n of props.nodes) await api.update(n.id, { parentId: at });
      toast('Moved', 'success');
      props.onMoved();
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };

  return (
    <Dialog title={props.nodes.length === 1 ? `Move "${props.nodes[0].name}"` : `Move ${props.nodes.length} items`} onClose={props.onClose}>
      <nav className="breadcrumb small">
        {here.data?.path.map((c, i, all) =>
          i === all.length - 1 ? (
            <strong key={c.id}>{label(c.id, c.name)}</strong>
          ) : (
            <span key={c.id} className="crumb">
              <button className="link-btn" onClick={() => setAt(c.id)}>{label(c.id, c.name)}</button>
              <span className="sep">/</span>
            </span>
          ),
        )}
      </nav>
      <div className="picker">
        {here.loading && !here.data && <p className="muted">Loading…</p>}
        {here.data && folders.length === 0 && <p className="muted">No folders in here.</p>}
        {folders.map((f) => (
          <button key={f.id} className="picker-row" onClick={() => setAt(f.id)}>
            <Icon name="folder" /> {f.name}
          </button>
        ))}
      </div>
      <div className="dialog-actions">
        <button className="btn" onClick={props.onClose}>Cancel</button>
        <button className="btn primary" onClick={move} disabled={!here.data || at === props.start}>Move here</button>
      </div>
    </Dialog>
  );
}
