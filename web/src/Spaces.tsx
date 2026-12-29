import { useState, type FormEvent } from 'react';
import { api, type ApiToken, type Space, type TokenAccess } from './api';
import { ask, Icon, toast, useLoad } from './ui';
import { copyText, errorMessage, formatDate } from './util';

export const LEVELS: Record<TokenAccess, { label: string; means: string }> = {
  read: { label: 'Read', means: 'Reads what is in the space.' },
  publish: { label: 'Read and freeze', means: 'Also turns a folder of the space into an artifact.' },
  issue: { label: 'Read, freeze and accept uploads', means: 'Also lets others add new artifacts. What a service usually needs.' },
  write: { label: 'Read, write and delete', means: 'Also changes and deletes what is in the space, artifacts included.' },
};

export const KEEPING = [[0, 'For good'], [7, '7 days'], [30, '30 days'], [90, '90 days'], [365, '1 year']] as const;

export const EXPIRY = [[0, 'Never'], [7, 'In 7 days'], [30, 'In 30 days'], [90, 'In 90 days'], [365, 'In 1 year']] as const;

/** One key in a list: what it is for, what it may do, until when, and the way to end it. */
export function KeyRow({ k, level, onRevoke }: { k: ApiToken; level: string; onRevoke: () => void }) {
  return (
    <li className={k.expired ? 'dim' : ''}>
      <span className="key-name"><Icon name="key" size={15} /><strong>{k.name}</strong></span>
      <span className="key-level">{level}{k.keepDays ? <span className="sub"> · what it stores is kept {k.keepDays} days</span> : null}</span>
      <span className="key-when">{k.expired ? 'expired' : k.expiresAt ? `until ${new Date(k.expiresAt).toLocaleDateString()}` : 'no expiry'}</span>
      <span className="key-when">{k.lastUsedAt ? `used ${formatDate(k.lastUsedAt)}` : 'never used'}</span>
      <button className="btn small danger" onClick={onRevoke}>Revoke</button>
    </li>
  );
}

/** A key just made. It is shown this once and nowhere afterwards. */
export function FreshKey({ k, onDone }: { k: ApiToken; onDone: () => void }) {
  return (
    <div className="space-token" role="status">
      <p>Key <strong>{k.name}</strong>. Copy it now: it is not shown again.</p>
      <div className="space-token-row">
        <code>{k.token}</code>
        <button className="btn small" onClick={async () => toast((await copyText(k.token ?? '')) ? 'Key copied' : 'Could not copy', 'success')}>
          <Icon name="copy" size={15} /> Copy
        </button>
        <button className="btn small" onClick={onDone}>Done</button>
      </div>
    </div>
  );
}

export async function confirmRevoke(k: ApiToken): Promise<boolean> {
  const ok = await ask.confirm({ title: `Revoke "${k.name}"?`, message: 'Anything using this key stops working right away.', confirm: 'Revoke', danger: true });
  if (!ok) return false;
  try {
    await api.revokeToken(k.id);
    return true;
  } catch (err) {
    toast(errorMessage(err), 'error');
    return false;
  }
}

/** The keys of one connection, in plain sight wherever the connection is
 *  shown: who holds a way in, what each may do, and a way to add or end one.
 *  A connection may hold several, each with rights and an expiry of its own. */
export function ConnectionKeys({ space, onChange }: { space: Space; onChange?: () => void }) {
  const tokens = useLoad(() => api.spaceTokens(space.id), [space.id]);
  const [adding, setAdding] = useState(false);
  const [name, setName] = useState('');
  const [access, setAccess] = useState<TokenAccess>('issue');
  const [days, setDays] = useState(0);
  const [keep, setKeep] = useState(0);
  const [fresh, setFresh] = useState<ApiToken | null>(null);
  const [limit, setLimit] = useState(String(Math.round(space.quotaBytes / 1024 / 1024)));
  const [editLimit, setEditLimit] = useState(false);

  const saveLimit = async (e: FormEvent) => {
    e.preventDefault();
    const mb = Number(limit);
    if (!Number.isFinite(mb) || mb < 0) return toast('The limit must be a number of megabytes', 'error');
    try {
      await api.updateSpace(space.id, mb);
      toast('Limit saved', 'success');
      setEditLimit(false);
      onChange?.();
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };
  const add = async (e: FormEvent) => {
    e.preventDefault();
    try {
      setFresh(await api.createSpaceToken(space.id, { name, access, expiresInDays: days, keepDays: access === 'read' ? 0 : keep }));
      setName('');
      setAdding(false);
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    tokens.reload();
  };
  const revoke = async (k: ApiToken) => {
    if (!(await confirmRevoke(k))) return;
    if (fresh?.id === k.id) setFresh(null);
    tokens.reload();
  };
  const items = tokens.data?.tokens ?? [];
  const mb = Math.round(space.quotaBytes / 1024 / 1024);

  return (
    <section className="keys" aria-label={`Keys of ${space.name}`}>
      <div className="keys-head">
        <p className="section-label">Keys of {space.name}</p>
        <span className="sub">Each works inside this space only.</span>
        <span className="grow" />
        {editLimit ? (
          <form className="keys-limit" onSubmit={saveLimit}>
            <input className="input mono" inputMode="numeric" aria-label="Limit in megabytes" value={limit} onChange={(e) => setLimit(e.target.value)} autoFocus />
            <span className="sub">MB, 0 = no limit of its own</span>
            <button className="btn small primary">Save</button>
            <button type="button" className="btn small" onClick={() => setEditLimit(false)}>Cancel</button>
          </form>
        ) : (
          <button className="btn small" onClick={() => setEditLimit(true)}>{mb > 0 ? `Limit ${mb} MB` : 'No limit'}</button>
        )}
        {!adding && <button className="btn small primary" onClick={() => setAdding(true)}><Icon name="plus" size={15} /> Add key</button>}
      </div>
      {fresh?.token && <FreshKey k={fresh} onDone={() => setFresh(null)} />}
      {adding && (
        <form className="keys-add" onSubmit={add}>
          <label className="field">
            <span>Key for</span>
            <input className="input" placeholder="e.g. server, viewer, CI" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoFocus />
          </label>
          <label className="field">
            <span>May</span>
            <select className="input" value={access} onChange={(e) => setAccess(e.target.value as TokenAccess)}>
              {(Object.keys(LEVELS) as TokenAccess[]).map((a) => <option key={a} value={a}>{LEVELS[a].label}</option>)}
            </select>
          </label>
          <label className="field">
            <span>Expires</span>
            <select className="input" value={days} onChange={(e) => setDays(Number(e.target.value))}>
              {EXPIRY.map(([d, label]) => <option key={d} value={d}>{label}</option>)}
            </select>
          </label>
          {access !== 'read' && (
            <label className="field">
              <span>Keeps what it stores</span>
              <select className="input" value={keep} onChange={(e) => setKeep(Number(e.target.value))}>
                {KEEPING.map(([d, label]) => <option key={d} value={d}>{label}</option>)}
              </select>
            </label>
          )}
          <div className="keys-add-actions">
            <button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button>
            <button type="submit" className="btn primary">Make key</button>
          </div>
          <p className="sub keys-add-note">
            {LEVELS[access].means}
            {access !== 'read' && keep > 0 && ` Each artifact it stores is deleted, with its files, ${keep} days after it was made.`}
          </p>
        </form>
      )}
      {items.length > 0 ? (
        <ul className="key-list">
          {items.map((k) => <KeyRow key={k.id} k={k} level={LEVELS[k.access]?.label ?? k.access} onRevoke={() => void revoke(k)} />)}
        </ul>
      ) : tokens.data && !adding && (
        <p className="sub keys-empty">No key yet, so nothing can get into this space. Add one for the service.</p>
      )}
    </section>
  );
}
