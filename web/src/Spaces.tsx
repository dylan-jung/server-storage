import { useState, type FormEvent } from 'react';
import { api, type ApiToken, type Space, type TokenAccess } from './api';
import { ask, Dialog, Icon, toast, useLoad } from './ui';
import { copyText, errorMessage, formatDate } from './util';

type SpaceAccess = Exclude<TokenAccess, 'write'>;

const ACCESS: Record<SpaceAccess, { label: string; means: string }> = {
  read: { label: 'Read', means: 'Reads what is in the space.' },
  publish: { label: 'Read and freeze', means: 'Also turns a folder of the space into an artifact.' },
  issue: { label: 'Read, freeze and accept uploads', means: 'Also lets others add new artifacts. For the service itself.' },
};

/** Everything the owner decides about one service's space: its limit, and
 *  the tokens the service gets in with. A service may hold several tokens,
 *  each with rights and an expiry of its own. */
export function SpaceDialog({ space, onClose }: { space: Space; onClose: () => void }) {
  const tokens = useLoad(() => api.spaceTokens(space.id), [space.id]);
  const [limit, setLimit] = useState(String(Math.round(space.quotaBytes / 1024 / 1024)));
  const [name, setName] = useState('');
  const [access, setAccess] = useState<SpaceAccess>('issue');
  const [days, setDays] = useState(0);
  const [fresh, setFresh] = useState<ApiToken | null>(null);

  const saveLimit = async () => {
    const mb = Number(limit);
    if (!Number.isFinite(mb) || mb < 0) return toast('The limit must be a number of megabytes', 'error');
    try {
      await api.updateSpace(space.id, mb);
      toast('Limit saved', 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
  };
  const add = async (e: FormEvent) => {
    e.preventDefault();
    try {
      setFresh(await api.createSpaceToken(space.id, { name, access, expiresInDays: days }));
      setName('');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    tokens.reload();
  };
  const revoke = async (t: ApiToken) => {
    const ok = await ask.confirm({ title: `Revoke "${t.name}"?`, message: 'Anything using this token stops working right away.', confirm: 'Revoke', danger: true });
    if (!ok) return;
    try {
      await api.revokeToken(t.id);
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    if (fresh?.id === t.id) setFresh(null);
    tokens.reload();
  };
  const items = tokens.data?.tokens ?? [];

  return (
    <Dialog title={`Space of ${space.name}`} onClose={onClose} wide>
      <div className="space-settings">
        <section>
          <p className="section-label">Limit</p>
          <div className="form-row tight">
            <input className="input mono" inputMode="numeric" aria-label="Limit in megabytes" value={limit} onChange={(e) => setLimit(e.target.value)} />
            <span className="sub">MB. 0 means only the limit of the whole storage applies.</span>
            <button className="btn small" onClick={() => void saveLimit()}>Save</button>
          </div>
        </section>

        <section>
          <p className="section-label">Tokens</p>
          <p className="sub">Each token works inside this space only. Give each part of the service its own, with no more than it needs.</p>
          {items.length > 0 && (
            <ul className="space-tokens">
              {items.map((t) => (
                <li key={t.id} className={t.expired ? 'dim' : ''}>
                  <span className="name-text">
                    <strong>{t.name}</strong>
                    <span className="sub">
                      {ACCESS[t.access as SpaceAccess]?.label ?? t.access}
                      {' · '}{t.expired ? 'expired' : t.expiresAt ? `until ${new Date(t.expiresAt).toLocaleDateString()}` : 'no expiry'}
                      {' · '}{t.lastUsedAt ? `used ${formatDate(t.lastUsedAt)}` : 'never used'}
                    </span>
                  </span>
                  <button className="icon-btn danger" aria-label={`Revoke ${t.name}`} onClick={() => void revoke(t)}><Icon name="trash" /></button>
                </li>
              ))}
            </ul>
          )}
          {fresh?.token && (
            <div className="space-token">
              <p>Token <strong>{fresh.name}</strong>. It is shown only now.</p>
              <div className="space-token-row">
                <code>{fresh.token}</code>
                <button className="btn small" onClick={async () => toast((await copyText(fresh.token ?? '')) ? 'Token copied' : 'Could not copy', 'success')}>
                  <Icon name="copy" size={15} /> Copy
                </button>
              </div>
            </div>
          )}
          <form className="form" onSubmit={add}>
            <div className="form-row">
              <label className="field">
                <span>New token for</span>
                <input className="input" placeholder="e.g. server, viewer, CI" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />
              </label>
              <label className="field">
                <span>May</span>
                <select className="input" value={access} onChange={(e) => setAccess(e.target.value as SpaceAccess)}>
                  {(Object.keys(ACCESS) as SpaceAccess[]).map((a) => <option key={a} value={a}>{ACCESS[a].label}</option>)}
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
            <p className="sub">{ACCESS[access].means} No token of a space can change or delete what is stored.</p>
            <div className="dialog-actions">
              <button type="button" className="btn" onClick={onClose}>Close</button>
              <button type="submit" className="btn primary"><Icon name="plus" /> Add token</button>
            </div>
          </form>
        </section>
      </div>
    </Dialog>
  );
}
