import { useEffect, useState } from 'react';
import QRCode from 'qrcode';
import { contentUrl, type Node, type Scope } from './api';
import { Markdown } from './Markdown';
import { FileIcon } from './ui';
import { kindOf } from './util';

const TEXT_PREVIEW_LIMIT = 512 * 1024;

/** Shows a file in the best way the browser can. */
export function Preview({ scope, node, siblings }: { scope: Scope; node: Node; siblings: Node[] }) {
  const kind = kindOf(node.name);
  const src = contentUrl(scope, node.id);
  const wantsText = (kind === 'text' || kind === 'markdown') && node.size <= TEXT_PREVIEW_LIMIT;
  const [text, setText] = useState<string | null>(null);

  useEffect(() => {
    setText(null);
    if (!wantsText) return;
    let live = true;
    fetch(src, { cache: 'no-store' })
      .then((r) => (r.ok ? r.text() : Promise.reject(new Error(String(r.status)))))
      .then((t) => live && setText(t))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [src, wantsText, node.sha256]);

  if (kind === 'image') return <div className="preview media"><img src={src} alt={node.name} /></div>;
  if (kind === 'video') return <div className="preview media"><video src={src} controls preload="metadata" /></div>;
  if (kind === 'audio') return <div className="preview media"><audio src={src} controls preload="metadata" /></div>;
  if (kind === 'pdf' && window.matchMedia('(min-width: 641px)').matches) {
    return <div className="preview"><iframe src={src} title={node.name} /></div>;
  }
  if (wantsText && text !== null) {
    return kind === 'markdown' ? (
      <div className="preview doc"><Markdown source={text} scope={scope} siblings={siblings} /></div>
    ) : (
      <div className="preview"><pre className="code">{text}</pre></div>
    );
  }
  if (wantsText) return <div className="preview placeholder muted">Loading…</div>;
  return (
    <div className="preview placeholder">
      <FileIcon node={node} large />
      <p className="muted">No preview for this type of file.</p>
    </div>
  );
}

export function Qr({ text, size = 160 }: { text: string; size?: number }) {
  const [url, setUrl] = useState('');
  useEffect(() => {
    let live = true;
    QRCode.toDataURL(text, { width: size * 2, margin: 0, errorCorrectionLevel: 'M' }).then(
      (u) => live && setUrl(u),
      () => live && setUrl(''),
    );
    return () => {
      live = false;
    };
  }, [text, size]);
  return url ? <img className="qr" src={url} width={size} height={size} alt="QR code for the link" /> : null;
}
