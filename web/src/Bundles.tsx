import { api, ApiError, type BundleInfo, type BundleManifest } from './api';
import { copyLink } from './dialogs';
import { ask, EmptyState, Icon, toast, useLoad } from './ui';
import { errorMessage, formatSize } from './util';

const rawUrl = (id: string, path: string) => `/a/${id}/raw/${path.split('/').map(encodeURIComponent).join('/')}`;

const show = (v: unknown) => (typeof v === 'object' && v !== null ? JSON.stringify(v) : String(v));

function Facts({ title, values }: { title: string; values?: Record<string, unknown> }) {
  const keys = Object.keys(values ?? {});
  if (keys.length === 0) return null;
  return (
    <section className="bundle-section">
      <h2>{title}</h2>
      <dl className="bundle-facts">
        {keys.map((k) => (
          <div key={k}><dt>{k}</dt><dd>{show(values![k])}</dd></div>
        ))}
      </dl>
    </section>
  );
}

/** What anyone with a bundle's address sees: the frozen results, laid out. */
export function BundlePage({ id }: { id: string }) {
  const loaded = useLoad(() => api.bundleManifest(id), [id]);
  if (loaded.error) {
    const gone = loaded.error instanceof ApiError && loaded.error.status === 410;
    return (
      <div className="center-screen">
        <EmptyState icon={gone ? 'trash' : 'search'} title={gone ? 'This was removed' : 'Nothing here'}>
          <p>{gone ? 'Its owner deleted these results. The address will not be used for anything else.' : 'Check that the address is complete.'}</p>
        </EmptyState>
      </div>
    );
  }
  const m: BundleManifest | undefined = loaded.data;
  if (!m) return <div className="center-screen"><p className="muted">Loading…</p></div>;

  const images = m.files.filter((f) => f.mediaType.startsWith('image/'));
  const where = [m.project, m.experiment, m.run].filter(Boolean).join(' / ');
  const size = m.files.reduce((n, f) => n + f.size, 0);
  return (
    <div className="bundle">
      <header className="bundle-head">
        <p className="bundle-where mono">{where}</p>
        <h1>{m.title}</h1>
        {m.description && <p className="bundle-lead">{m.description}</p>}
        <p className="meta-line muted">
          Frozen {new Date(m.createdAt).toLocaleString()} · {m.files.length} file{m.files.length === 1 ? '' : 's'} · {formatSize(size)}
          {m.code?.commit && <> · commit <span className="mono">{m.code.commit.slice(0, 10)}</span>{m.code.dirty ? ' (with uncommitted changes)' : ''}</>}
          {' · '}<a href={`/a/${id}/manifest.json`}>manifest.json</a>
        </p>
      </header>

      <Facts title="Metrics" values={m.metrics} />
      <Facts title="Parameters" values={m.params} />
      {m.command && (
        <section className="bundle-section"><h2>Command</h2><pre className="bundle-command">{m.command}</pre></section>
      )}

      {images.length > 0 && (
        <section className="bundle-section">
          <h2>Figures</h2>
          <div className="bundle-figures">
            {images.map((f) => (
              <figure key={f.path}>
                <a href={rawUrl(id, f.path)}><img src={rawUrl(id, f.path)} alt={f.title || f.path} loading="lazy" /></a>
                <figcaption>
                  <strong>{f.title || f.path}</strong>
                  {f.description && <span>{f.description}</span>}
                </figcaption>
              </figure>
            ))}
          </div>
        </section>
      )}

      <section className="bundle-section">
        <h2>Files</h2>
        <table className="files">
          <thead><tr><th>File</th><th>Kind</th><th className="size">Size</th></tr></thead>
          <tbody>
            {m.files.map((f) => (
              <tr key={f.path}>
                <td className="name">
                  <a className="name-link" href={rawUrl(id, f.path)}>
                    <span className="name-text">
                      <span className="mono">{f.path}</span>
                      {(f.title || f.description) && <span className="sub">{[f.title, f.description].filter(Boolean).join(': ')}</span>}
                    </span>
                  </a>
                </td>
                <td className="muted">{f.kind}</td>
                <td className="size">{formatSize(f.size)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>

      {(m.external?.length ?? 0) > 0 && (
        <section className="bundle-section">
          <h2>Kept elsewhere</h2>
          <dl className="bundle-facts wide">
            {m.external!.map((e, i) => (
              <div key={i}><dt>{e.title}</dt><dd><span className="mono">{e.target}</span>{e.note && <span className="sub"> {e.note}</span>}</dd></div>
            ))}
          </dl>
        </section>
      )}
    </div>
  );
}

/** The owner's list of everything published. */
export function PublishedPage({ onChange }: { onChange: () => void }) {
  const list = useLoad(api.listBundles, []);
  const items = list.data?.bundles ?? [];

  const remove = async (b: BundleInfo) => {
    const ok = await ask.confirm({
      title: `Delete "${b.title}"?`,
      message: 'Its address stops working for everyone and every note that links to it. This cannot be undone.',
      confirm: 'Delete',
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteBundle(b.id);
      toast('Deleted', 'success');
    } catch (err) {
      toast(errorMessage(err), 'error');
    }
    list.reload();
    onChange();
  };

  return (
    <div className="page">
      <header className="page-head"><h1>Published</h1></header>
      <p className="meta-line muted">Frozen copies of results. Anyone with an address can read it; the content never changes.</p>
      {list.data && items.length === 0 ? (
        <EmptyState icon="files" title="Nothing published yet">
          Run <span className="mono">server_storage.py publish &lt;folder&gt; --to project/experiment/run</span> to freeze a folder of results.
        </EmptyState>
      ) : (
        <table className="files">
          <thead>
            <tr><th>Title</th><th className="size">Files</th><th className="size">Size</th><th className="date">Frozen</th><th className="actions wide" /></tr>
          </thead>
          <tbody>
            {items.map((b) => (
              <tr key={b.id}>
                <td className="name">
                  <a className="name-link" href={`/a/${b.id}`} target="_blank" rel="noreferrer">
                    <span className="name-text"><span>{b.title}</span><span className="sub mono">{b.path}</span></span>
                  </a>
                </td>
                <td className="size">{b.files}</td>
                <td className="size">{formatSize(b.bytes)}</td>
                <td className="date">{new Date(b.createdAt).toLocaleDateString()}</td>
                <td className="actions wide">
                  <button className="btn small" onClick={() => void copyLink(b.url)}><Icon name="copy" size={15} /> Copy</button>
                  <button className="icon-btn danger" aria-label="Delete" onClick={() => void remove(b)}><Icon name="trash" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
