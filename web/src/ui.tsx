import {
  useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore,
  type FormEvent, type MouseEvent, type ReactNode,
} from 'react';
import type { Node } from './api';
import { extOf, kindOf } from './util';

// ---- routing: a few lines over the History API ----

const routeListeners = new Set<() => void>();
const subscribeRoute = (fn: () => void) => {
  routeListeners.add(fn);
  window.addEventListener('popstate', fn);
  return () => {
    routeListeners.delete(fn);
    window.removeEventListener('popstate', fn);
  };
};

export function navigate(to: string, replace = false) {
  if (replace) history.replaceState(null, '', to);
  else history.pushState(null, '', to);
  routeListeners.forEach((fn) => fn());
  window.scrollTo(0, 0);
}

export const usePath = () => useSyncExternalStore(subscribeRoute, () => location.pathname);

export function Link(props: { to: string; className?: string; title?: string; onClick?: (e: MouseEvent) => void; children: ReactNode }) {
  const onClick = (e: MouseEvent) => {
    props.onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    navigate(props.to);
  };
  return (
    <a href={props.to} className={props.className} title={props.title} onClick={onClick}>
      {props.children}
    </a>
  );
}

/** A tiny external store: a value plus subscribers. */
function createStore<T>(initial: T) {
  let value = initial;
  const subs = new Set<() => void>();
  return {
    get: () => value,
    set: (next: T) => {
      value = next;
      subs.forEach((fn) => fn());
    },
    subscribe: (fn: () => void) => {
      subs.add(fn);
      return () => subs.delete(fn);
    },
  };
}

// ---- icons (24px grid, stroked) ----

const ICONS = {
  folder: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
  files: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
  link: 'M10 13a5 5 0 0 0 7.07 0l2.83-2.83a5 5 0 0 0-7.07-7.07L11 4.93M14 11a5 5 0 0 0-7.07 0L4.1 13.83a5 5 0 0 0 7.07 7.07L13 19.07',
  trash: 'M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4h6v3',
  upload: 'M12 16V4M7 9l5-5 5 5M4 20h16',
  download: 'M12 4v12M7 11l5 5 5-5M4 20h16',
  plus: 'M12 5v14M5 12h14',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM21 21l-4.35-4.35',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  grid: 'M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z',
  list: 'M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01',
  logout: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9',
  x: 'M6 6l12 12M18 6L6 18',
  edit: 'M12 20h9M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4z',
  move: 'M5 9l-3 3 3 3M9 5l3-3 3 3M15 19l-3 3-3-3M19 9l3 3-3 3M2 12h20M12 2v20',
  copy: 'M9 9h10a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H9a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2zM5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1',
  back: 'M19 12H5M12 19l-7-7 7-7',
  restore: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5',
  key: 'M13 15.5a5.5 5.5 0 1 1-11 0 5.5 5.5 0 0 1 11 0zM21 2l-9.6 9.6M15.5 7.5l3 3L22 7l-3-3',
  sliders: 'M20 7h-9M14 17H5M17 20a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM7 10a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
  box: 'M12 3l8 4.5v9L12 21l-8-4.5v-9zM4 7.5l8 4.5 8-4.5M12 12v9',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
} as const;
export type IconName = keyof typeof ICONS;

/** The cabinet mark: a c in one stroke that runs on into its shelf. */
export function Logo({ size = 22 }: { size?: number }) {
  return (
    <svg className="logo" width={size} height={size} viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <path d="M21.500 9C19.500 5.500 13 5 9.500 9.500C6 14 7.500 20 12.500 21C16.500 21.800 20 19.500 21.500 17C18 21 9 24.500 4.500 25.500C12 25 21 25.500 28 27" stroke="currentColor" strokeWidth="2.9" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function Icon({ name, size = 18 }: { name: IconName; size?: number }) {
  return (
    <svg className="icon" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={ICONS[name]} />
    </svg>
  );
}

export function FileIcon({ node, thumb, large }: { node: Node; thumb?: string; large?: boolean }) {
  const cls = `file-icon${large ? ' large' : ''}`;
  if (node.kind === 'folder') {
    return <span className={`${cls} kind-folder`}><Icon name="folder" size={large ? 40 : 18} /></span>;
  }
  const kind = kindOf(node.name);
  // Small images get a real thumbnail; everything else an extension badge.
  if (thumb && kind === 'image' && node.size <= 3 * 1024 * 1024) {
    return <img className={`${cls} thumb`} src={thumb} alt="" loading="lazy" />;
  }
  return <span className={`${cls} kind-${kind}`}>{(extOf(node.name) || 'file').slice(0, 4)}</span>;
}

// ---- toasts ----

type ToastKind = 'info' | 'success' | 'error';
interface ToastItem {
  id: number;
  kind: ToastKind;
  text: string;
}
const toastStore = createStore<ToastItem[]>([]);
let nextToast = 1;

export function toast(text: string, kind: ToastKind = 'info') {
  const id = nextToast++;
  // Only the latest few stay on screen.
  toastStore.set([...toastStore.get(), { id, kind, text }].slice(-3));
  setTimeout(() => toastStore.set(toastStore.get().filter((t) => t.id !== id)), 3500);
}

export function Toasts() {
  const items = useSyncExternalStore(toastStore.subscribe, toastStore.get);
  return (
    <div className="toasts" aria-live="polite">
      {items.map((t) => (
        <div key={t.id} className={`toast ${t.kind}`}>{t.text}</div>
      ))}
    </div>
  );
}

// ---- dialogs ----

export function Dialog(props: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dlg = ref.current!;
    if (!dlg.open) dlg.showModal();
  }, []);
  return (
    <dialog
      ref={ref}
      className={`dialog${props.wide ? ' wide' : ''}`}
      onCancel={(e) => {
        e.preventDefault();
        props.onClose();
      }}
      onMouseDown={(e) => e.target === ref.current && props.onClose()}
    >
      <div className="dialog-body">
        <header className="dialog-head">
          <h2>{props.title}</h2>
          <button className="icon-btn" onClick={props.onClose} aria-label="Close"><Icon name="x" /></button>
        </header>
        {props.children}
      </div>
    </dialog>
  );
}

// Promise-based replacements for window.prompt / window.confirm.
type Ask =
  | { type: 'confirm'; title: string; message: string; confirm: string; danger?: boolean; resolve: (ok: boolean) => void }
  | { type: 'prompt'; title: string; label: string; initial: string; confirm: string; resolve: (v: string | null) => void };
const askStore = createStore<Ask | null>(null);

export const ask = {
  confirm: (o: { title: string; message: string; confirm?: string; danger?: boolean }) =>
    new Promise<boolean>((resolve) => askStore.set({ type: 'confirm', confirm: 'OK', ...o, resolve })),
  prompt: (o: { title: string; label: string; initial?: string; confirm?: string }) =>
    new Promise<string | null>((resolve) => askStore.set({ type: 'prompt', initial: '', confirm: 'OK', ...o, resolve })),
};

export function AskHost() {
  const current = useSyncExternalStore(askStore.subscribe, askStore.get);
  const [value, setValue] = useState('');
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (current?.type !== 'prompt') return;
    setValue(current.initial);
    // Select the name without its extension, as file managers do.
    requestAnimationFrame(() => {
      const el = input.current;
      if (!el) return;
      const dot = current.initial.lastIndexOf('.');
      el.focus();
      el.setSelectionRange(0, dot > 0 ? dot : current.initial.length);
    });
  }, [current]);
  if (!current) return null;

  const close = (result: boolean | string | null) => {
    askStore.set(null);
    (current.resolve as (v: unknown) => void)(result);
  };
  const cancel = () => close(current.type === 'confirm' ? false : null);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    close(current.type === 'confirm' ? true : value.trim() || null);
  };
  return (
    <Dialog title={current.title} onClose={cancel}>
      <form onSubmit={submit} className="form">
        {current.type === 'confirm' ? (
          <p className="pre-line">{current.message}</p>
        ) : (
          <label className="field">
            <span>{current.label}</span>
            <input ref={input} className="input" value={value} onChange={(e) => setValue(e.target.value)} />
          </label>
        )}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={cancel}>Cancel</button>
          <button className={`btn ${current.type === 'confirm' && current.danger ? 'danger' : 'primary'}`} autoFocus={current.type === 'confirm'}>
            {current.confirm}
          </button>
        </div>
      </form>
    </Dialog>
  );
}

// ---- menus ----

export interface MenuItem {
  label: string;
  icon?: IconName;
  danger?: boolean;
  onSelect: () => void;
}

/** A popup menu at a screen position; closes on outside click, Escape or scroll. */
export function Menu({ items, x, y, onClose }: { items: MenuItem[]; x: number; y: number; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState({ left: x, top: y });

  useLayoutEffect(() => {
    const el = ref.current!;
    const r = el.getBoundingClientRect();
    // Keep the menu inside the window.
    setPos({
      left: Math.max(8, Math.min(x, window.innerWidth - r.width - 8)),
      top: Math.max(8, Math.min(y, window.innerHeight - r.height - 8)),
    });
    (el.querySelector('button') as HTMLButtonElement | null)?.focus();
  }, [x, y]);

  useEffect(() => {
    const away = (e: Event) => !ref.current?.contains(e.target as globalThis.Node) && onClose();
    const key = (e: KeyboardEvent) => e.key === 'Escape' && onClose();
    document.addEventListener('mousedown', away);
    document.addEventListener('keydown', key);
    window.addEventListener('scroll', onClose, true);
    window.addEventListener('resize', onClose);
    return () => {
      document.removeEventListener('mousedown', away);
      document.removeEventListener('keydown', key);
      window.removeEventListener('scroll', onClose, true);
      window.removeEventListener('resize', onClose);
    };
  }, [onClose]);

  return (
    <div ref={ref} className="menu" role="menu" style={pos}>
      {items.map((item) => (
        <button key={item.label} role="menuitem" className={item.danger ? 'danger' : ''}
          onClick={() => {
            onClose();
            item.onSelect();
          }}>
          {item.icon && <Icon name={item.icon} size={16} />}
          {item.label}
        </button>
      ))}
    </div>
  );
}

/** A button that opens a Menu underneath itself. */
export function MenuButton(props: { items: MenuItem[]; className?: string; label: string; children: ReactNode }) {
  const [at, setAt] = useState<{ x: number; y: number } | null>(null);
  return (
    <>
      <button className={props.className} aria-label={props.label} aria-haspopup="menu"
        onClick={(e) => {
          const r = e.currentTarget.getBoundingClientRect();
          setAt({ x: r.left, y: r.bottom + 4 });
        }}>
        {props.children}
      </button>
      {at && <Menu items={props.items} x={at.x} y={at.y} onClose={() => setAt(null)} />}
    </>
  );
}

/** Runs an async loader whenever deps change; reload() runs it again. */
export function useLoad<T>(loader: () => Promise<T>, deps: unknown[]) {
  const [state, setState] = useState<{ data?: T; error?: unknown; loading: boolean }>({ loading: true });
  const [tick, setTick] = useState(0);
  useEffect(() => {
    let live = true;
    setState((s) => ({ ...s, loading: true }));
    loader().then(
      (data) => live && setState({ data, loading: false }),
      (error) => live && setState({ error, loading: false }),
    );
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);
  return { ...state, reload: () => setTick((t) => t + 1) };
}

export function EmptyState({ icon, title, children }: { icon: IconName; title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <Icon name={icon} size={40} />
      <p className="empty-title">{title}</p>
      {children && <div className="empty-text">{children}</div>}
    </div>
  );
}
