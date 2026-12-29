// Thin client for the server's JSON API.

export interface Node {
  id: string;
  parentId: string;
  name: string;
  kind: 'folder' | 'file';
  size: number;
  contentType?: string;
  sha256?: string;
  /** Number of live share links pointing at this node (admin only). */
  shares: number;
  /** Set once the node is sealed: its content can no longer change. */
  sealedAt?: number;
  location?: string;
  createdAt: number;
  updatedAt: number;
  trashedAt?: number;
  /** Set on a folder a service stored as one whole and froze at an address. */
  artifact?: Artifact;
}

export interface Artifact {
  id: string;
  url: string;
  title: string;
  description?: string;
  values?: Record<string, unknown>;
  files: number;
  bytes: number;
  createdAt: number;
  /** What it belongs to in the service that stored it: a project, a note. */
  context?: { kind: string; id: string; name: string }[];
  /** The key it came in through; absent when the owner made it. */
  storedBy?: { id: string; name: string };
  /** When it will be deleted, in ms; absent when it is kept for good. */
  keptUntil?: number;
}

/** The part of the library one connected service fills. */
export interface Space {
  id: string;
  name: string;
  rootId: string;
  quotaBytes: number;
  usedBytes: number;
  artifacts: number;
  lastActivity?: number;
  createdAt: number;
}

export interface Crumb {
  id: string;
  name: string;
}

export interface Listing {
  node: Node;
  path: Crumb[];
  children?: Node[];
  /** The service space this folder lies in, if any. */
  space?: Space;
}

export interface Share {
  token: string;
  nodeId: string;
  nodeName: string;
  nodeKind: 'folder' | 'file';
  protected: boolean;
  expired: boolean;
  expiresAt?: number;
  createdAt: number;
  downloads: number;
}

export interface ShareInfo {
  protected: boolean;
  unlocked: boolean;
  node?: Node;
  expiresAt?: number;
}

export interface Session {
  setupRequired: boolean;
  admin: boolean;
  /** People log in at the sign-in service, not with a password kept here. */
  sso: boolean;
}

/** A service asking to be connected, as the owner sees it before deciding. */
export interface ConnectRequest {
  id: string;
  service: string;
  space: string;
  access: TokenAccess;
  code: string;
  from: string;
  returnHost: string;
  state: 'pending' | 'approved' | 'denied' | 'claimed';
  spaceExists: boolean;
  createdAt: number;
  expiresAt: number;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message);
  }
}

export interface ArtifactManifest {
  id: string; title: string; description?: string;
  project?: string; experiment?: string; run?: string;
  createdAt: string; command?: string;
  code?: { repo?: string; commit?: string; dirty?: boolean };
  params?: Record<string, unknown>; metrics?: Record<string, unknown>;
  files: { path: string; kind: string; title: string; description: string; mediaType: string; size: number; sha256: string }[];
  external?: { title: string; target: string; note?: string }[];
}

async function request<T>(method: string, url: string, body?: unknown): Promise<T> {
  const res = await fetch(url, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, data.code ?? 'error', data.error ?? `HTTP ${res.status}`);
  return data as T;
}

/**
 * A Scope is one way into the tree: the normal API, or a share link.
 * Read-only screens take a Scope so they work the same in both.
 */
export interface Scope {
  /** API prefix: "/api" or "/api/s/<token>". */
  api: string;
  /** Page prefix: "" or "/s/<token>". */
  pages: string;
  shareToken?: string;
}

export const mainScope: Scope = { api: '/api', pages: '' };
export const shareScope = (token: string): Scope => ({
  api: `/api/s/${token}`,
  pages: `/s/${token}`,
  shareToken: token,
});

export const contentUrl = (scope: Scope, id: string, download = false) =>
  `${scope.api}/nodes/${id}/content${download ? '?download' : ''}`;

export const archiveUrl = (scope: Scope, ids: string[]) => `${scope.api}/archive?ids=${ids.join(',')}`;

/** The page a share link opens. */
export const sharePageUrl = (token: string) => `${location.origin}/s/${token}`;
/** Direct address of a shared file's bytes, for embedding or curl. */
export const shareRawUrl = (token: string) => `${location.origin}/s/${token}/raw`;

export const api = {
  session: () => request<Session>('GET', '/api/session'),
  setup: (username: string, password: string) => request('POST', '/api/setup', { username, password }),
  login: (username: string, password: string) => request('POST', '/api/login', { username, password }),
  logout: () => request<{ redirect?: string }>('POST', '/api/logout'),

  describe: (scope: Scope, id: string) => request<Listing>('GET', `${scope.api}/nodes/${id}`),
  search: (q: string) => request<{ results: Node[] }>('GET', `/api/search?q=${encodeURIComponent(q)}`),
  listTokens: () => request<{ tokens: ApiToken[] }>('GET', '/api/tokens'),
  createToken: (input: { name: string; expiresInDays: number }) =>
    request<ApiToken>('POST', '/api/tokens', input),
  revokeToken: (id: string) => request<void>('DELETE', `/api/tokens/${id}`),
  usage: () => request<{ files: number; bytes: number; quota: number }>('GET', '/api/usage'),

  createFolder: (parent: string, name: string) => request<Node>('POST', `/api/nodes/${parent}/folders`, { name }),
  update: (id: string, patch: { name?: string; parentId?: string }) =>
    request<Node>('PATCH', `/api/nodes/${id}`, patch),
  trash: (ids: string[]) => request<void>('POST', '/api/trash', { ids }),

  listTrash: () => request<{ items: Node[] }>('GET', '/api/trash'),
  restore: (id: string) => request<Node>('POST', `/api/trash/${id}/restore`),
  purge: (id: string) => request<void>('DELETE', `/api/trash/${id}`),
  emptyTrash: () => request<void>('DELETE', '/api/trash'),

  listShares: () => request<{ shares: Share[] }>('GET', '/api/shares'),
  createShare: (input: { nodeId: string; slug?: string; password?: string; expiresInHours?: number }) =>
    request<Share>('POST', '/api/shares', input),
  revokeShare: (token: string) => request<void>('DELETE', `/api/shares/${token}`),

  listSpaces: () => request<{ spaces: Space[] }>('GET', '/api/spaces'),
  createSpace: (name: string, quotaMB: number) => request<Space>('POST', '/api/spaces', { name, quotaMB }),
  spaceTokens: (id: string) => request<{ tokens: ApiToken[] }>('GET', `/api/spaces/${id}/tokens`),
  createSpaceToken: (id: string, input: { name: string; access: TokenAccess; expiresInDays: number; keepDays?: number }) =>
    request<ApiToken>('POST', `/api/spaces/${id}/tokens`, input),
  updateSpace: (id: string, quotaMB: number) => request<void>('PATCH', `/api/spaces/${id}`, { quotaMB }),
  connectRequest: (id: string) => request<ConnectRequest>('GET', `/api/connect/requests/${id}`),
  approveConnect: (id: string, input: { space: string; quotaMB: number; access: TokenAccess; expiresInDays: number }) =>
    request<{ returnUrl: string }>('POST', `/api/connect/requests/${id}/approve`, input),
  denyConnect: (id: string) => request<{ returnUrl: string }>('POST', `/api/connect/requests/${id}/deny`, {}),
  deleteArtifact: (id: string) => request<void>('DELETE', `/api/bundles/${id}`),
  artifactManifest: (id: string) => request<ArtifactManifest>('GET', `/a/${id}/manifest.json`),

  shareInfo: (token: string) => request<ShareInfo>('GET', `/api/s/${token}`),
  unlockShare: (token: string, password: string) => request('POST', `/api/s/${token}/unlock`, { password }),
};

export type Conflict = 'error' | 'rename' | 'replace';

export interface UploadOptions {
  conflict?: Conflict;
  /** Only replace if the current content still has this hash. */
  expect?: string;
  onProgress?: (fraction: number) => void;
}

/** Uploads one file as the raw request body, reporting progress. */
export function upload(parent: string, name: string, body: Blob | string, opts: UploadOptions = {}): Promise<Node> {
  return new Promise((resolve, reject) => {
    const params = new URLSearchParams({ name, conflict: opts.conflict ?? 'error' });
    if (opts.expect !== undefined) params.set('expect', opts.expect);
    const xhr = new XMLHttpRequest();
    xhr.open('POST', `/api/nodes/${parent}/files?${params}`);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) opts.onProgress?.(e.loaded / e.total);
    };
    xhr.onload = () => {
      let data: any = {};
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        /* not JSON */
      }
      if (xhr.status >= 200 && xhr.status < 300) resolve(data as Node);
      else reject(new ApiError(xhr.status, data.code ?? 'error', data.error ?? `HTTP ${xhr.status}`));
    };
    xhr.onerror = () => reject(new ApiError(0, 'network', 'Network error'));
    xhr.send(body);
  });
}

export type TokenAccess = 'read' | 'publish' | 'issue' | 'write';

export interface ApiToken {
  /** How long what the key stores is kept, in days; 0 = for good. */
  keepDays?: number;
  /** The service space the token is confined to, if any. */
  space?: string;
  id: string;
  name: string;
  readOnly: boolean;
  access: TokenAccess;
  /** For an issue token: the folder its uploads are confined to. */
  uploadsBelow?: string;
  createdAt: number;
  expiresAt?: number;
  lastUsedAt?: number;
  expired: boolean;
  /** Only in the reply that creates the token. */
  token?: string;
}
