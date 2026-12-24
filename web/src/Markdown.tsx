import { useMemo } from 'react';
import { marked } from 'marked';
import DOMPurify from 'dompurify';
import hljs from 'highlight.js/lib/common';
import 'highlight.js/styles/github-dark.css';
import { contentUrl, type Node, type Scope } from './api';

marked.setOptions({ gfm: true, breaks: false });

const isRelative = (url: string) => !/^([a-z][a-z0-9+.-]*:|\/|#|\?)/i.test(url);

/**
 * Renders markdown safely. Relative links and images ("![](photo.png)") are
 * resolved against the files sitting next to the document.
 */
export function Markdown({ source, scope, siblings }: { source: string; scope: Scope; siblings: Node[] }) {
  const html = useMemo(() => {
    if (!source.trim()) return '<p class="preview-empty">Nothing to preview yet.</p>';
    const tpl = document.createElement('template');
    tpl.innerHTML = DOMPurify.sanitize(marked.parse(source, { async: false }), { USE_PROFILES: { html: true } });

    const byName = new Map(siblings.map((n) => [n.name, n]));
    const resolve = (url: string) => {
      if (!isRelative(url)) return null;
      let name = url.split(/[?#]/)[0];
      try {
        name = decodeURIComponent(name);
      } catch {
        /* keep as typed */
      }
      const node = byName.get(name.replace(/^\.\//, '').normalize('NFC'));
      return node ? contentUrl(scope, node.id) : null;
    };

    tpl.content.querySelectorAll('img[src]').forEach((img) => {
      const to = resolve(img.getAttribute('src')!);
      if (to) img.setAttribute('src', to);
      img.setAttribute('loading', 'lazy');
    });
    tpl.content.querySelectorAll('a[href]').forEach((a) => {
      const href = a.getAttribute('href')!;
      const to = resolve(href);
      if (to) a.setAttribute('href', to);
      if (!href.startsWith('#')) {
        a.setAttribute('target', '_blank');
        a.setAttribute('rel', 'noopener noreferrer');
      }
    });
    tpl.content.querySelectorAll('pre code').forEach((code) => {
      const lang = [...code.classList].find((c) => c.startsWith('language-'))?.slice(9);
      const text = code.textContent ?? '';
      const result = lang && hljs.getLanguage(lang) ? hljs.highlight(text, { language: lang }) : hljs.highlightAuto(text);
      code.innerHTML = result.value; // hljs output is escaped
      code.classList.add('hljs');
    });
    return tpl.innerHTML;
  }, [source, scope, siblings]);

  return <div className="markdown-body" dangerouslySetInnerHTML={{ __html: html }} />;
}
