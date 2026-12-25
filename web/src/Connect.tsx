import { useState, type FormEvent } from 'react';
import { api, ApiError, type TokenAccess } from './api';
import { Link, Logo, useLoad } from './ui';
import { errorMessage } from './util';

const LEVELS: TokenAccess[] = ['read', 'publish', 'issue', 'write'];
const MEANS: Record<TokenAccess, string> = {
  read: 'Read what is in the space',
  publish: 'Read, and freeze folders into artifacts',
  issue: 'Read, freeze, and accept uploads',
  write: 'Add, change and delete files in the space',
};

/** A service asked to be connected; the owner decides here, once. What is
 *  chosen on this screen replaces what the service asked for. */
export function ConnectPage({ id }: { id: string }) {
  const req = useLoad(() => api.connectRequest(id), [id]);
  const [space, setSpace] = useState<string | null>(null);
  const [limit, setLimit] = useState('0');
  const [access, setAccess] = useState<TokenAccess | null>(null);
  const [days, setDays] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [done, setDone] = useState<'approved' | 'denied' | null>(null);

  const r = req.data;
  const card = (body: React.ReactNode) => (
    <div className="center-screen">
      <div className="auth-card connect-card form">
        <div className="brand"><Logo size={26} />cabinet</div>
        {body}
      </div>
    </div>
  );
  if (!r) {
    const gone = req.error instanceof ApiError && (req.error.status === 410 || req.error.status === 404);
    return card(
      <>
        <h1>{req.loading ? 'Loading…' : gone ? 'This request is no longer open' : 'Could not load the request'}</h1>
        {!req.loading && <p className="muted">{gone ? 'It ran out or never existed. Start the connection again from the service.' : errorMessage(req.error)}</p>}
        {!req.loading && <Link to="/" className="btn block">Back to files</Link>}
      </>,
    );
  }
  const state = done ?? (r.state === 'pending' ? null : r.state);
  if (state) {
    return card(
      <>
        <h1>{state === 'denied' ? 'Declined' : 'Connected'}</h1>
        <p className="muted">
          {state === 'denied'
            ? `${r.service} was not connected.`
            : `${r.service} now collects its token by itself. You do not need to copy anything.`}
        </p>
        <Link to="/" className="btn block">Back to files</Link>
      </>,
    );
  }

  const spaceName = space ?? r.space;
  const isNew = !(r.spaceExists && spaceName === r.space);
  const level = access ?? r.access;
  const finish = (result: 'approved' | 'denied', returnUrl: string) => {
    if (returnUrl) window.location.assign(returnUrl);
    else setDone(result);
  };
  const approve = async (e: FormEvent) => {
    e.preventDefault();
    const mb = Number(limit);
    if (!Number.isFinite(mb) || mb < 0) return setError('The limit must be a number of megabytes');
    setBusy(true);
    setError('');
    try {
      finish('approved', (await api.approveConnect(id, { space: spaceName, quotaMB: mb, access: level, expiresInDays: days })).returnUrl);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };
  const deny = async () => {
    setBusy(true);
    try {
      finish('denied', (await api.denyConnect(id)).returnUrl);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return card(
    <form onSubmit={approve} className="form">
      <h1>Connect {r.service}?</h1>
      <p className="muted">
        Something calling itself <strong>{r.service}</strong> asks for a space here. Approve only if you started this yourself
        and it shows the same code.
      </p>
      <p className="connect-code" aria-label="Confirmation code">{r.code}</p>
      <dl className="facts">
        <dt>From</dt><dd>{r.from}</dd>
        <dt>Asked</dt><dd>{new Date(r.createdAt).toLocaleTimeString()}</dd>
        <dt>Open until</dt><dd>{new Date(r.expiresAt).toLocaleTimeString()}</dd>
        {r.returnHost && <><dt>Returns to</dt><dd>{r.returnHost}</dd></>}
      </dl>
      <label className="field">
        <span>Space</span>
        <input className="input" value={spaceName} onChange={(e) => setSpace(e.target.value)} required maxLength={100} />
        <span className="sub">{isNew ? 'A new space with this name is made.' : 'This space exists. It gets one more token.'}</span>
      </label>
      {isNew && (
        <label className="field">
          <span>Limit (MB)</span>
          <input className="input mono" inputMode="numeric" value={limit} onChange={(e) => setLimit(e.target.value)} />
          <span className="sub">0 means only the limit of the whole storage applies.</span>
        </label>
      )}
      <label className="field">
        <span>It may</span>
        <select className="input" value={level} onChange={(e) => setAccess(e.target.value as TokenAccess)}>
          {LEVELS.slice(0, LEVELS.indexOf(r.access) + 1).map((a) => <option key={a} value={a}>{MEANS[a]}</option>)}
        </select>
        <span className="sub">It asked for: {MEANS[r.access].toLowerCase()}. Only inside its space.</span>
      </label>
      <label className="field">
        <span>Token expires</span>
        <select className="input" value={days} onChange={(e) => setDays(Number(e.target.value))}>
          <option value={0}>Never</option>
          <option value={30}>In 30 days</option>
          <option value={90}>In 90 days</option>
          <option value={365}>In 1 year</option>
        </select>
      </label>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="connect-actions">
        <button type="button" className="btn" disabled={busy} onClick={() => void deny()}>Decline</button>
        <button type="submit" className="btn primary" disabled={busy}>Approve</button>
      </div>
    </form>,
  );
}
