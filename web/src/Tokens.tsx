import { useState, type FormEvent } from 'react';
import { api, type ApiToken, type Space } from './api';
import { ConnectionKeys, confirmRevoke, EXPIRY, FreshKey, KeyRow } from './Spaces';
import { ask, Icon, Link, toast, useLoad } from './ui';
import { errorMessage, formatSize } from './util';

const folderHref = (id: string) => `/f/${id}`;

/** Every key there is, on one page: each connection with its keys, and the
 *  master keys that act as the owner. */
export function KeysPage() {
  const spaces = useLoad(api.listSpaces, []);
  const list = spaces.data?.spaces ?? [];

  const connect = async () => {
    const name = await ask.prompt({ title: 'Connect a service', label: 'Name of the service (it becomes the name of its space)', confirm: 'Connect' });
    if (!name) return;
    try {
      await api.createSpace(name, 0);
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    spaces.reload();
  };

  return (
    <div className="page keys-page">
      <header className="page-head">
        <h1>Keys</h1>
        <button className="btn primary" onClick={() => void connect()}><Icon name="plus" /> Connect a service</button>
      </header>
      <p className="meta-line muted">
        A key lets a program in. Each connected service has its own keys, which work inside its space only.
        A master key is yours: it does everything you can.
      </p>

      {list.map((s: Space) => (
        <article key={s.id} className="connection">
          <header className="connection-head">
            <Link to={folderHref(s.rootId)} className="connection-name">{s.name}</Link>
            <span className="sub">
              {s.artifacts} {s.artifacts === 1 ? 'artifact' : 'artifacts'} · {formatSize(s.usedBytes)}
              {s.quotaBytes > 0 && ` of ${formatSize(s.quotaBytes)}`}
            </span>
          </header>
          <ConnectionKeys space={s} onChange={spaces.reload} />
        </article>
      ))}
      {spaces.data && list.length === 0 && <p className="sub keys-empty">No service is connected yet.</p>}

      <MasterKeys />
    </div>
  );
}

function MasterKeys() {
  const tokens = useLoad(api.listTokens, []);
  const items = tokens.data?.tokens ?? [];
  const [adding, setAdding] = useState(false);
  const [name, setName] = useState('');
  const [days, setDays] = useState(0);
  const [fresh, setFresh] = useState<ApiToken | null>(null);

  const add = async (e: FormEvent) => {
    e.preventDefault();
    try {
      setFresh(await api.createToken({ name, expiresInDays: days }));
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

  return (
    <article className="connection master">
      <header className="connection-head">
        <span className="connection-name">Master keys</span>
        <span className="sub">Act as you everywhere: all files, trash, shared links, connections and their keys.</span>
      </header>
      <section className="keys" aria-label="Master keys">
        <div className="keys-head">
          <p className="section-label">For your own agent or script</p>
          <span className="sub">Give one only to something you would hand your login to.</span>
          <span className="grow" />
          {!adding && <button className="btn small primary" onClick={() => setAdding(true)}><Icon name="plus" size={15} /> Add master key</button>}
        </div>
        {fresh?.token && <FreshKey k={fresh} onDone={() => setFresh(null)} />}
        {adding && (
          <form className="keys-add" onSubmit={add}>
            <label className="field">
              <span>Key for</span>
              <input className="input" placeholder="e.g. my agent" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoFocus />
            </label>
            <label className="field">
              <span>Expires</span>
              <select className="input" value={days} onChange={(e) => setDays(Number(e.target.value))}>
                {EXPIRY.map(([d, label]) => <option key={d} value={d}>{label}</option>)}
              </select>
            </label>
            <div className="keys-add-actions">
              <button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button>
              <button type="submit" className="btn primary">Make key</button>
            </div>
          </form>
        )}
        {items.length > 0 ? (
          <ul className="key-list">
            {items.map((k) => <KeyRow key={k.id} k={k} level="Everything" onRevoke={() => void revoke(k)} />)}
          </ul>
        ) : tokens.data && !adding && <p className="sub keys-empty">No master key.</p>}
      </section>
    </article>
  );
}
