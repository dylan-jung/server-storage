import { useState, type FormEvent, type ReactNode } from 'react';
import { api } from './api';
import { Browser } from './Browser';
import { FileView } from './FileView';
import { Editor } from './Editor';
import { TrashPage, SharesPage } from './Admin';
import { KeysPage } from './Tokens';
import { ArtifactPage } from './Artifacts';
import { SharePage } from './SharePage';
import { ConnectPage } from './Connect';
import { AskHost, EmptyState, Icon, Link, Logo, Toasts, useLoad, usePath, type IconName } from './ui';
import { errorMessage, formatSize } from './util';

export function App() {
  const path = usePath();
  const session = useLoad(api.session, []);

  let screen: ReactNode;
  const share = path.match(/^\/s\/([^/]+)(?:\/(f|v)\/([^/]+))?\/?$/);
  const artifact = path.match(/^\/a\/([^/]+)\/?$/);
  const connect = path.match(/^\/connect\/([^/]+)\/?$/);
  if (artifact) {
    // Published results are read by address alone, like share links.
    screen = <ArtifactPage id={artifact[1]} />;
  } else if (share) {
    // Share links work without a session and never show the admin's app.
    screen = <SharePage token={share[1]} view={share[2] as 'f' | 'v' | undefined} id={share[3]} />;
  } else if (!session.data) {
    screen = (
      <div className="center-screen">
        {session.loading ? <p className="muted">Loading…</p> : <p className="error">Could not reach the server.</p>}
      </div>
    );
  } else if (session.data.setupRequired) {
    screen = <AuthForm mode="setup" onDone={session.reload} />;
  } else if (!session.data.admin && session.data.sso) {
    screen = <SignIn path={path} />;
  } else if (!session.data.admin) {
    screen = <AuthForm mode="login" onDone={session.reload} />;
  } else if (connect) {
    // Deciding on a connection is its own screen: nothing else to click.
    screen = <ConnectPage id={connect[1]} />;
  } else {
    screen = <AdminApp path={path} />;
  }

  return (
    <>
      {screen}
      <AskHost />
      <Toasts />
    </>
  );
}

function AdminApp({ path }: { path: string }) {
  const usage = useLoad(api.usage, [path]);
  const m = path.match(/^\/(f|v|e)\/([^/]+)\/?$/);

  let page: ReactNode;
  if (path === '/' || m?.[1] === 'f') page = <Browser folderId={m?.[2] ?? 'root'} onChange={usage.reload} />;
  else if (m?.[1] === 'v') page = <FileView id={m[2]} />;
  else if (m?.[1] === 'e') page = <Editor id={m[2]} />;
  else if (path === '/shares') page = <SharesPage />;
  else if (path === '/trash') page = <TrashPage onChange={usage.reload} />;
  else if (['/settings', '/keys', '/tokens'].includes(path)) page = <KeysPage />;
  else page = <NotFound />;

  const section = path === '/shares' ? 'shares' : path === '/trash' ? 'trash' : ['/settings', '/keys', '/tokens'].includes(path) ? 'keys' : 'files';
  const nav = (to: string, key: string, icon: IconName, label: string) => (
    <Link to={to} className={`nav-item${section === key ? ' active' : ''}`}>
      <Icon name={icon} />
      <span>{label}</span>
    </Link>
  );

  return (
    <div className="app">
      <header className="topbar">
        <Link to="/" className="brand"><Logo />cabinet</Link>
        <nav className="nav">
          {nav('/', 'files', 'files', 'My files')}
          {nav('/shares', 'shares', 'link', 'Shared links')}
          {nav('/trash', 'trash', 'trash', 'Trash')}
        </nav>
        <span className="grow" />
        {usage.data && <UsageMeter {...usage.data} />}
        {nav('/settings', 'keys', 'sliders', 'Settings')}
        <button
          className="nav-item"
          onClick={async () => {
            const out = await api.logout();
            // A full load drops everything the signed-in app had in memory.
            // With a sign-in service, leave through it so it forgets us too.
            location.assign(out.redirect || '/');
          }}
        >
          <Icon name="logout" />
          <span>Log out</span>
        </button>
      </header>
      <main className="main">{page}</main>
    </div>
  );
}

export function NotFound({ home = '/' }: { home?: string }) {
  return (
    <EmptyState icon="search" title="Nothing here">
      <p>It may have been moved or deleted.</p>
      <p><Link to={home} className="btn">Back to start</Link></p>
    </EmptyState>
  );
}

const SIGNIN_ERRORS: Record<string, string> = {
  not_owner: 'That account is not the owner of this cabinet.',
  unavailable: 'The sign-in service could not be reached. Try again in a moment.',
  failed: 'Signing in did not complete. Try again.',
};

/** Logging in happens at the sign-in service. With nothing to say we go
 *  straight there and come back to the same address; after a failure we
 *  stop and say why, so the browser does not bounce back and forth. */
function SignIn({ path }: { path: string }) {
  const why = new URLSearchParams(location.search).get('signin');
  const next = why ? '/' : path + location.search;
  const href = `/auth/login?next=${encodeURIComponent(next)}`;
  if (!why) {
    location.replace(href);
    return <div className="center-screen"><p className="muted">Signing in…</p></div>;
  }
  return (
    <div className="center-screen">
      <div className="auth-card form">
        <div className="brand"><Logo size={26} />cabinet</div>
        <h1>Log in</h1>
        <p className="error" role="alert">{SIGNIN_ERRORS[why] ?? SIGNIN_ERRORS.failed}</p>
        <a className="btn primary block" href={href}>Log in</a>
      </div>
    </div>
  );
}

function AuthForm({ mode, onDone }: { mode: 'setup' | 'login'; onDone: () => void }) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      if (mode === 'setup') await api.setup(username, password);
      else await api.login(username, password);
      onDone();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="center-screen">
      <form onSubmit={submit} className="auth-card form">
        <div className="brand"><Logo size={26} />cabinet</div>
        <h1>{mode === 'setup' ? 'Create the admin account' : 'Log in'}</h1>
        {mode === 'setup' && (
          <p className="muted">This is a fresh install. The account you create here is the one that manages all files.</p>
        )}
        <label className="field">
          <span>Username</span>
          <input className="input" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
        </label>
        <label className="field">
          <span>Password{mode === 'setup' && ' (8+ characters)'}</span>
          <input className="input" type="password" autoComplete={mode === 'setup' ? 'new-password' : 'current-password'}
            value={password} onChange={(e) => setPassword(e.target.value)} required minLength={mode === 'setup' ? 8 : undefined} />
        </label>
        {error && <p className="error" role="alert">{error}</p>}
        <button className="btn primary block" disabled={busy}>{mode === 'setup' ? 'Create account' : 'Log in'}</button>
      </form>
    </div>
  );
}

function UsageMeter({ bytes, files, quota }: { bytes: number; files: number; quota: number }) {
  if (!quota) {
    return <p className="usage">{formatSize(bytes)} · {files} file{files === 1 ? '' : 's'}</p>;
  }
  const ratio = Math.min(bytes / quota, 1);
  const level = ratio >= 1 ? ' full' : ratio >= 0.9 ? ' high' : '';
  return (
    <div className={`usage${level}`} title={ratio >= 1 ? 'Storage is full. Emptying the trash frees space.' : undefined}>
      <span>{formatSize(bytes)} / {formatSize(quota)}</span>
      <div className="progress" role="progressbar" aria-label="Storage used" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(ratio * 100)}>
        <span style={{ width: `${ratio * 100}%` }} />
      </div>
    </div>
  );
}
