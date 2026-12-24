import { useState, type FormEvent } from 'react';
import { api, type ApiToken, type TokenAccess } from './api';
import { ask, Dialog, EmptyState, Icon, toast, useLoad } from './ui';
import { copyText, errorMessage, formatDate } from './util';

/** Credentials for scripts and agents: made here, shown once, revocable. */
export function TokensPage() {
  const tokens = useLoad(api.listTokens, []);
  const items = tokens.data?.tokens ?? [];
  const [creating, setCreating] = useState(false);
  const [fresh, setFresh] = useState<ApiToken | null>(null);

  const revoke = async (t: ApiToken) => {
    const ok = await ask.confirm({
      title: `Revoke "${t.name}"?`,
      message: 'Anything using this token stops working right away.',
      confirm: 'Revoke',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.revokeToken(t.id);
      toast('Token revoked', 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    tokens.reload();
  };

  return (
    <div className="page">
      <header className="page-head">
        <h1>API tokens</h1>
        <button className="btn primary" onClick={() => setCreating(true)}><Icon name="plus" /> New token</button>
      </header>
      <p className="meta-line muted">
        Your own tokens, for your scripts and agents: they reach the whole library. Send one as <code>Authorization: Bearer …</code>.
        {' '}A connected service does not get one of these; its tokens live in its space, under Connected services on the Files page.
      </p>
      {tokens.data && items.length === 0 ? (
        <EmptyState icon="key" title="No tokens yet">Create one for each program that needs access, so each can be revoked alone.</EmptyState>
      ) : (
        <table className="files">
          <thead>
            <tr><th>Name</th><th>Access</th><th className="date">Last used</th><th className="date">Expires</th><th className="actions" /></tr>
          </thead>
          <tbody>
            {items.map((t) => (
              <tr key={t.id} className={t.expired ? 'dim' : ''}>
                <td><span className="name-text"><span>{t.name}</span><span className="sub">created {formatDate(t.createdAt)}</span></span></td>
                <td>{ACCESS[t.access]}{t.access === 'issue' && <span className="sub"> into {t.uploadsBelow ? `${t.uploadsBelow}/` : 'any folder'}</span>}</td>
                <td className="date">{t.lastUsedAt ? formatDate(t.lastUsedAt) : 'never'}</td>
                <td className="date">{t.expired ? 'expired' : t.expiresAt ? new Date(t.expiresAt).toLocaleDateString() : 'never'}</td>
                <td className="actions">
                  <button className="icon-btn danger" aria-label={`Revoke ${t.name}`} onClick={() => void revoke(t)}><Icon name="trash" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {creating && (
        <CreateToken
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false);
            setFresh(t);
            tokens.reload();
          }}
        />
      )}
      {fresh && (
        <Dialog title="Copy your token now" onClose={() => setFresh(null)} wide>
          <p className="muted">This is the only time it is shown. If you lose it, revoke it and make a new one.</p>
          <code className="secret">{fresh.token}</code>
          <div className="dialog-actions">
            <button className="btn" onClick={async () => toast((await copyText(fresh.token ?? '')) ? 'Token copied' : 'Could not copy', 'success')}>
              <Icon name="copy" /> Copy
            </button>
            <button className="btn primary" onClick={() => setFresh(null)}>Done</button>
          </div>
        </Dialog>
      )}
    </div>
  );
}

const ACCESS: Record<TokenAccess, string> = {
  write: 'Read and write',
  issue: 'Read, publish and accept uploads',
  publish: 'Read and publish',
  read: 'Read only',
};

function CreateToken({ onClose, onCreated }: { onClose: () => void; onCreated: (t: ApiToken) => void }) {
  const [name, setName] = useState('');
  const [access, setAccess] = useState<TokenAccess>('write');
  const [below, setBelow] = useState('');
  const [days, setDays] = useState(0);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    try {
      onCreated(await api.createToken({ name, access, uploadsBelow: below, expiresInDays: days }));
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };
  return (
    <Dialog title="New API token" onClose={onClose}>
      <form className="form" onSubmit={submit}>
        <label className="field">
          <span>Name</span>
          <input className="input" placeholder="What will use it, e.g. backup script" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoFocus />
        </label>
        <div className="form-row">
          <label className="field">
            <span>Access</span>
            <select className="input" value={access} onChange={(e) => setAccess(e.target.value as TokenAccess)}>
              {(Object.keys(ACCESS) as TokenAccess[]).filter((a) => a !== 'issue').map((a) => <option key={a} value={a}>{ACCESS[a]}</option>)}
            </select>
          </label>
          <label className="field">
            <span>Expires</span>
            <select className="input" value={days} onChange={(e) => setDays(Number(e.target.value))}>
              <option value={0}>Never</option>
              <option value={7}>In 7 days</option>
              <option value={30}>In 30 days</option>
              <option value={90}>In 90 days</option>
              <option value={365}>In 1 year</option>
            </select>
          </label>
        </div>
        {access === 'issue' && (
          <label className="field">
            <span>Accept uploads only below this folder</span>
            <input className="input mono" placeholder="labbook" value={below} onChange={(e) => setBelow(e.target.value)} required />
            <span className="sub">Whoever holds this token can let others add new files there and publish them. It cannot change or delete anything.</span>
          </label>
        )}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary">Create token</button>
        </div>
      </form>
    </Dialog>
  );
}
