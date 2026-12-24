export type FileKind = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'text' | 'archive' | 'doc' | 'other';

const KINDS: Record<Exclude<FileKind, 'other'>, string[]> = {
  image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg'],
  video: ['mp4', 'webm', 'mov', 'm4v', 'ogv'],
  audio: ['mp3', 'wav', 'ogg', 'm4a', 'flac', 'aac', 'opus'],
  pdf: ['pdf'],
  markdown: ['md', 'markdown'],
  text: [
    'txt', 'log', 'csv', 'tsv', 'json', 'yaml', 'yml', 'toml', 'ini', 'xml', 'html', 'htm', 'css', 'js', 'mjs',
    'ts', 'tsx', 'jsx', 'py', 'java', 'kt', 'c', 'h', 'cpp', 'go', 'rs', 'rb', 'php', 'sh', 'sql', 'env', 'conf',
  ],
  archive: ['zip', 'tar', 'gz', 'tgz', '7z', 'rar', 'bz2', 'xz'],
  doc: ['doc', 'docx', 'hwp', 'hwpx', 'ppt', 'pptx', 'xls', 'xlsx', 'odt', 'key', 'pages', 'numbers'],
};

const EXT_TO_KIND = new Map<string, FileKind>();
for (const [kind, exts] of Object.entries(KINDS)) for (const e of exts) EXT_TO_KIND.set(e, kind as FileKind);

export function extOf(name: string): string {
  const i = name.lastIndexOf('.');
  return i > 0 ? name.slice(i + 1).toLowerCase() : '';
}

export const kindOf = (name: string): FileKind => EXT_TO_KIND.get(extOf(name)) ?? 'other';
export const isEditable = (name: string) => ['markdown', 'text'].includes(kindOf(name));

export function formatSize(bytes: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let n = bytes;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${i === 0 ? n : n.toFixed(n >= 100 ? 0 : 1)} ${units[i]}`;
}

export function formatDate(ms: number): string {
  const diff = Date.now() - ms;
  if (diff >= 0 && diff < 60e3) return 'just now';
  if (diff >= 0 && diff < 3600e3) return `${Math.floor(diff / 60e3)} min ago`;
  if (diff >= 0 && diff < 86400e3) return `${Math.floor(diff / 3600e3)} h ago`;
  return new Date(ms).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.cssText = 'position:fixed;opacity:0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  }
}

export const errorMessage = (err: unknown) => (err instanceof Error ? err.message : String(err));

const KIND_LABEL: Record<FileKind, string> = {
  image: 'Image', video: 'Video', audio: 'Audio', pdf: 'PDF', markdown: 'Markdown',
  text: 'Text', archive: 'Archive', doc: 'Document', other: 'File',
};
/** A word for what a file is, for the Kind column. */
export const kindLabel = (name: string) => KIND_LABEL[kindOf(name)];
