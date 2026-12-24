import { useCallback, useEffect, useRef, useState, type ClipboardEvent, type DragEvent, type KeyboardEvent } from 'react';
import { api, contentUrl, mainScope, upload, ApiError, type Node } from './api';
import { NotFound } from './App';
import { Markdown } from './Markdown';
import { ask, Icon, Link, toast } from './ui';
import { errorMessage, kindOf } from './util';

type Mode = 'edit' | 'split' | 'preview';
const MAX_EDIT_BYTES = 2 * 1024 * 1024;
const draftKey = (id: string) => `ss-draft:${id}`;

interface Loaded {
  node: Node;
  siblings: Node[];
}

export function Editor({ id }: { id: string }) {
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [failure, setFailure] = useState<'missing' | 'too-large' | 'error' | null>(null);
  const [text, setText] = useState('');
  const [saved, setSaved] = useState('');
  const [status, setStatus] = useState<{ text: string; kind: '' | 'dirty' | 'saved' | 'error' }>({ text: '', kind: '' });
  const [mode, setMode] = useState<Mode>(() => {
    const stored = (localStorage.getItem('ss-editor-mode') as Mode) || 'split';
    return window.innerWidth <= 760 && stored === 'split' ? 'edit' : stored;
  });
  const [saving, setSaving] = useState(false);
  const area = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    let live = true;
    setLoaded(null);
    setFailure(null);
    (async () => {
      try {
        const { node } = await api.describe(mainScope, id);
        if (node.kind !== 'file') return live && setFailure('missing');
        if (node.size > MAX_EDIT_BYTES) return live && setFailure('too-large');
        const [content, parent] = await Promise.all([
          fetch(contentUrl(mainScope, id), { cache: 'no-store' }).then((r) => r.text()),
          api.describe(mainScope, node.parentId),
        ]);
        if (!live) return;
        let initial = content;
        const draft = localStorage.getItem(draftKey(id));
        if (draft !== null && draft !== content) {
          const restore = await ask.confirm({
            title: 'Restore unsaved changes?',
            message: 'This file has edits from an earlier session that were never saved.',
            confirm: 'Restore',
          });
          if (!live) return;
          if (restore) initial = draft;
          else localStorage.removeItem(draftKey(id));
        }
        setLoaded({ node, siblings: parent.children ?? [] });
        setSaved(content);
        setText(initial);
      } catch (err) {
        if (live) setFailure(err instanceof ApiError && err.status === 404 ? 'missing' : 'error');
      }
    })();
    return () => {
      live = false;
    };
  }, [id]);

  const dirty = text !== saved;
  const isMarkdown = loaded ? kindOf(loaded.node.name) === 'markdown' : false;

  // Keep a local draft so a closed tab or crash does not lose work.
  useEffect(() => {
    if (!loaded) return;
    const timer = setTimeout(() => {
      if (dirty) localStorage.setItem(draftKey(id), text);
      else localStorage.removeItem(draftKey(id));
    }, 500);
    return () => clearTimeout(timer);
  }, [text, dirty, loaded, id]);

  useEffect(() => {
    if (!dirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty]);

  const save = useCallback(async () => {
    if (!loaded || saving) return;
    setSaving(true);
    setStatus({ text: 'Saving…', kind: '' });
    const body = text;
    const put = (expect?: string) =>
      upload(loaded.node.parentId, loaded.node.name, body, { conflict: 'replace', expect });
    try {
      let node: Node;
      try {
        // Only overwrite the version we started from.
        node = await put(loaded.node.sha256 ?? '');
      } catch (err) {
        if (!(err instanceof ApiError) || err.status !== 409) throw err;
        const overwrite = await ask.confirm({
          title: 'This file changed elsewhere',
          message: 'It was modified since you opened it. Overwrite it with your version?',
          confirm: 'Overwrite',
          danger: true,
        });
        if (!overwrite) {
          setStatus({ text: 'Not saved: the file changed elsewhere', kind: 'error' });
          return;
        }
        node = await put();
      }
      setLoaded((l) => l && { ...l, node });
      setSaved(body);
      localStorage.removeItem(draftKey(id));
      setStatus({ text: 'Saved', kind: 'saved' });
    } catch (err) {
      setStatus({ text: errorMessage(err), kind: 'error' });
    } finally {
      setSaving(false);
    }
  }, [loaded, saving, text, id]);

  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        void save();
      }
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [save]);

  const insert = (snippet: string) => {
    const el = area.current;
    if (!el) return;
    el.setRangeText(snippet, el.selectionStart, el.selectionEnd, 'end');
    setText(el.value);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Tab') {
      e.preventDefault();
      insert('  ');
    }
  };

  // Pasted or dropped images are uploaded next to the document and linked.
  const attach = async (files: File[]) => {
    if (!loaded) return;
    for (const file of files) {
      const name = file.name && file.name !== 'image.png' ? file.name : `pasted-${Date.now()}.${file.type.split('/')[1] || 'png'}`;
      try {
        const node = await upload(loaded.node.parentId, name, file, { conflict: 'rename' });
        setLoaded((l) => l && { ...l, siblings: [...l.siblings, node] });
        insert(`![${node.name}](${encodeURIComponent(node.name)})\n`);
      } catch (err) {
        toast(errorMessage(err), 'error');
      }
    }
  };
  const images = (list: FileList | undefined) => [...(list ?? [])].filter((f) => f.type.startsWith('image/'));
  const onPaste = (e: ClipboardEvent) => {
    const files = images(e.clipboardData.files);
    if (files.length) {
      e.preventDefault();
      void attach(files);
    }
  };
  const onDrop = (e: DragEvent) => {
    const files = images(e.dataTransfer.files);
    if (files.length) {
      e.preventDefault();
      void attach(files);
    }
  };

  if (failure === 'missing') return <NotFound />;
  if (failure === 'too-large') return <p className="page-note muted">This file is too large to edit in the browser. Download it instead.</p>;
  if (failure) return <p className="page-note error">Could not open this file.</p>;
  if (!loaded) return <p className="page-note muted">Loading…</p>;

  const shown: Mode = isMarkdown ? mode : 'edit';
  const words = text.trim() ? text.trim().split(/\s+/).length : 0;
  const shownStatus = dirty && status.kind !== 'error' ? { text: 'Unsaved changes', kind: 'dirty' } : status;

  return (
    <div className="page editor-page">
      <header className="page-head">
        <nav className="breadcrumb">
          <Link to={`/v/${id}`} className="icon-btn" title="Back to the file"><Icon name="back" /></Link>
          <h1>{loaded.node.name}</h1>
        </nav>
        <div className="head-actions">
          <span className={`status ${shownStatus.kind}`} role="status">{shownStatus.text}</span>
          {isMarkdown && (
            <div className="segmented text" role="group" aria-label="Layout">
              {(['edit', 'split', 'preview'] as Mode[]).map((m) => (
                <button key={m} type="button" className={`${shown === m ? 'on' : ''}${m === 'split' ? ' wide-only' : ''}`}
                  onClick={() => { setMode(m); localStorage.setItem('ss-editor-mode', m); }}>
                  {m[0].toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
          )}
          <button className="btn primary" onClick={() => void save()} disabled={saving || !dirty}>Save</button>
        </div>
      </header>

      <div className={`workspace mode-${shown}`}>
        <section className="pane pane-editor">
          <textarea ref={area} className="editor" spellCheck={false} value={text} placeholder="Start typing…" aria-label="File content"
            onChange={(e) => setText(e.target.value)} onKeyDown={onKeyDown} onPaste={onPaste} onDrop={onDrop} />
        </section>
        {isMarkdown && (
          <section className="pane pane-preview">
            <Markdown source={text} scope={mainScope} siblings={loaded.siblings} />
          </section>
        )}
      </div>

      <p className="hint muted">
        <kbd>Ctrl</kbd>+<kbd>S</kbd> saves · <kbd>Tab</kbd> inserts two spaces
        {isMarkdown && ' · paste or drop an image to upload it next to this file'} · {words} words
      </p>
    </div>
  );
}
