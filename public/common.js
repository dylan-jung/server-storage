// Shared helpers for every page. Exposed as window.SS.
(() => {
    const KINDS = {
        image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg'],
        video: ['mp4', 'webm', 'mov', 'm4v', 'ogv'],
        audio: ['mp3', 'wav', 'ogg', 'm4a', 'flac', 'aac', 'opus'],
        pdf: ['pdf'],
        markdown: ['md', 'markdown'],
        text: ['txt', 'log', 'csv', 'tsv', 'json', 'yaml', 'yml', 'toml', 'ini', 'xml', 'html', 'htm', 'css',
            'js', 'mjs', 'ts', 'tsx', 'jsx', 'py', 'java', 'kt', 'c', 'h', 'cpp', 'go', 'rs', 'rb', 'php',
            'sh', 'sql', 'env', 'conf'],
        archive: ['zip', 'tar', 'gz', 'tgz', '7z', 'rar', 'bz2', 'xz'],
        doc: ['doc', 'docx', 'hwp', 'hwpx', 'ppt', 'pptx', 'xls', 'xlsx', 'odt', 'key', 'pages', 'numbers'],
    };
    const EXT_TO_KIND = {};
    for (const [kind, exts] of Object.entries(KINDS)) exts.forEach((e) => { EXT_TO_KIND[e] = kind; });

    const extOf = (name) => {
        const i = name.lastIndexOf('.');
        return i > 0 ? name.slice(i + 1).toLowerCase() : '';
    };
    const kindOf = (name) => EXT_TO_KIND[extOf(name)] || 'other';
    const isMarkdown = (name) => kindOf(name) === 'markdown';

    const escapeHtml = (str) => String(str).replace(/[&<>"']/g, (c) => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[c]));

    function formatSize(bytes) {
        if (!Number.isFinite(bytes)) return '';
        const units = ['B', 'KB', 'MB', 'GB', 'TB'];
        let i = 0;
        let n = bytes;
        while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
        return `${i === 0 ? n : n.toFixed(n >= 100 ? 0 : 1)} ${units[i]}`;
    }

    function formatDate(ms) {
        if (!ms) return '';
        const d = new Date(ms);
        const diff = Date.now() - ms;
        if (diff >= 0 && diff < 60e3) return 'just now';
        if (diff >= 0 && diff < 3600e3) return `${Math.floor(diff / 60e3)} min ago`;
        if (diff >= 0 && diff < 86400e3) return `${Math.floor(diff / 3600e3)} h ago`;
        return d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
    }

    const dataUrl = (name) => `/data/${encodeURIComponent(name)}`;

    // ---- Toasts ----
    let toastHost = null;
    function toast(message, kind = 'info', ms = 3200) {
        if (!toastHost) {
            toastHost = document.createElement('div');
            toastHost.className = 'toast-host';
            toastHost.setAttribute('aria-live', 'polite');
            document.body.appendChild(toastHost);
        }
        const el = document.createElement('div');
        el.className = `toast toast-${kind}`;
        el.textContent = message;
        toastHost.appendChild(el);
        setTimeout(() => {
            el.classList.add('leaving');
            setTimeout(() => el.remove(), 250);
        }, ms);
    }

    async function copyText(text, okMessage = 'Link copied') {
        try {
            await navigator.clipboard.writeText(text);
        } catch (_) {
            const ta = document.createElement('textarea');
            ta.value = text;
            ta.style.cssText = 'position:fixed;opacity:0';
            document.body.appendChild(ta);
            ta.select();
            const ok = document.execCommand('copy');
            ta.remove();
            if (!ok) { toast('Could not copy', 'error'); return false; }
        }
        toast(okMessage, 'success');
        return true;
    }

    // ---- Auth ----
    let loginPromise = null;
    function login() {
        if (loginPromise) return loginPromise;
        loginPromise = new Promise((resolve) => {
            const dlg = document.createElement('dialog');
            dlg.className = 'dialog';
            dlg.innerHTML = `
                <form method="dialog" class="dialog-form">
                    <h3>Login required</h3>
                    <p class="muted">Enter the admin password to make changes.</p>
                    <input type="password" class="text-input" placeholder="Password" autocomplete="current-password" required>
                    <p class="dialog-error" hidden></p>
                    <div class="dialog-actions">
                        <button type="button" class="btn btn-ghost" data-cancel>Cancel</button>
                        <button type="submit" class="btn btn-primary">Login</button>
                    </div>
                </form>`;
            document.body.appendChild(dlg);
            const input = dlg.querySelector('input');
            const errEl = dlg.querySelector('.dialog-error');
            const finish = (ok) => { dlg.close(); dlg.remove(); loginPromise = null; resolve(ok); };
            dlg.querySelector('[data-cancel]').addEventListener('click', () => finish(false));
            dlg.addEventListener('cancel', (e) => { e.preventDefault(); finish(false); });
            dlg.querySelector('form').addEventListener('submit', async (e) => {
                e.preventDefault();
                try {
                    const res = await fetch('/api/login', {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({ password: input.value }),
                    });
                    if (res.ok) return finish(true);
                    const body = await res.json().catch(() => ({}));
                    errEl.textContent = body.error || 'Login failed';
                } catch (_) {
                    errEl.textContent = 'Network error';
                }
                errEl.hidden = false;
                input.select();
            });
            dlg.showModal();
            input.focus();
        });
        return loginPromise;
    }

    // fetch() that prompts for login on 401 and retries once.
    async function api(url, opts = {}) {
        let res = await fetch(url, opts);
        if (res.status === 401 && await login()) res = await fetch(url, opts);
        return res;
    }

    async function apiError(res) {
        const body = await res.json().catch(() => ({}));
        return body.error || `HTTP ${res.status}`;
    }

    // ---- Upload with progress ----
    function uploadFile(file, { conflict = 'overwrite', onProgress, name } = {}) {
        const attempt = () => new Promise((resolve, reject) => {
            const fd = new FormData();
            fd.append('file', file, name || file.name);
            const xhr = new XMLHttpRequest();
            xhr.open('POST', `/upload?conflict=${conflict}`);
            if (onProgress) {
                xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
            }
            xhr.onload = () => {
                let body = {};
                try { body = JSON.parse(xhr.responseText); } catch (_) {}
                if (xhr.status >= 200 && xhr.status < 300) resolve(body);
                else reject(Object.assign(new Error(body.error || `HTTP ${xhr.status}`), { status: xhr.status }));
            };
            xhr.onerror = () => reject(new Error('Network error'));
            xhr.send(fd);
        });
        return attempt().catch(async (err) => {
            if (err.status === 401 && await login()) return attempt();
            throw err;
        });
    }

    // ---- File list rendering ----
    function fileIcon(file) {
        const kind = kindOf(file.name);
        const ext = extOf(file.name);
        // Small images get a real thumbnail; everything else an extension badge.
        if (kind === 'image' && file.size <= 3 * 1024 * 1024) {
            return `<img class="file-thumb" src="${dataUrl(file.name)}" alt="" loading="lazy">`;
        }
        return `<span class="file-badge kind-${kind}">${escapeHtml((ext || 'file').slice(0, 4))}</span>`;
    }

    function fileRow(file, actionsHtml, { selectable = false, href } = {}) {
        const safe = escapeHtml(file.name);
        return `
            <div class="file-item" data-name="${safe}">
                ${selectable ? `<input type="checkbox" class="file-check" aria-label="Select ${safe}">` : ''}
                <a href="${href || dataUrl(file.name)}" class="file-name">
                    ${fileIcon(file)}
                    <span class="file-text">
                        <span class="file-title">${safe}</span>
                        <span class="file-meta">${formatSize(file.size)} · ${formatDate(file.mtime)}</span>
                    </span>
                </a>
                <div class="file-actions">${actionsHtml}</div>
            </div>`;
    }

    const SORTS = {
        name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' }),
        newest: (a, b) => b.mtime - a.mtime,
        oldest: (a, b) => a.mtime - b.mtime,
        largest: (a, b) => b.size - a.size,
        smallest: (a, b) => a.size - b.size,
    };

    function applyView(files, { query = '', sort = 'name' } = {}) {
        const q = query.trim().toLowerCase();
        const out = q ? files.filter((f) => f.name.toLowerCase().includes(q)) : files.slice();
        return out.sort(SORTS[sort] || SORTS.name);
    }

    const sortOptions = `
        <option value="name">Name</option>
        <option value="newest">Newest</option>
        <option value="oldest">Oldest</option>
        <option value="largest">Largest</option>
        <option value="smallest">Smallest</option>`;

    function getPref(key, fallback) {
        try { return localStorage.getItem(key) || fallback; } catch (_) { return fallback; }
    }
    function setPref(key, value) {
        try { localStorage.setItem(key, value); } catch (_) {}
    }

    window.SS = {
        extOf, kindOf, isMarkdown, escapeHtml, formatSize, formatDate, dataUrl,
        toast, copyText, login, api, apiError, uploadFile,
        fileIcon, fileRow, applyView, sortOptions, getPref, setPref,
    };
})();
