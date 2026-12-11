// Client for the wiki + forum (/api/community/*). The server renders Markdown
// to safe HTML (internal/community/markdown.go); pages insert `html` as-is.
import { mutate } from "./api";

export interface Author {
  id: number;
  name: string;
  admin?: boolean;
}

export interface WikiPage {
  slug: string;
  title: string;
  body: string;
  html: string;
  rev: number;
  locked: boolean;
  /** Hidden from everyone but admins. */
  adminOnly: boolean;
  createdAt: string;
  updatedAt: string;
  createdByAuthor: Author;
  updatedByAuthor: Author;
  canEdit: boolean;
}

export interface WikiSummary {
  slug: string;
  title: string;
  rev: number;
  locked: boolean;
  adminOnly: boolean;
  updatedAt: string;
  updatedByAuthor: Author;
}

export interface WikiRevision {
  rev: number;
  title: string;
  body?: string;
  summary: string;
  createdAt: string;
  author: Author;
}

export interface Category {
  slug: string;
  name: string;
  description: string;
  adminOnly: boolean;
  /** Only admins see it (the contact inbox). */
  private?: boolean;
  threads: number;
  lastPostAt?: string;
}

export interface Thread {
  id: number;
  category: string;
  categoryName: string;
  nodePubkey?: string;
  title: string;
  createdAt: string;
  lastPostAt: string;
  replies: number;
  pinned: boolean;
  locked: boolean;
  hidden: boolean;
  /** In an admins-only category (the contact inbox). */
  private?: boolean;
  author: Author;
  lastAuthor: Author;
}

export interface Post {
  id: number;
  threadId: number;
  body: string;
  html?: string;
  createdAt: string;
  editedAt?: string;
  /** '' visible, 'author' deleted by its author, 'moderator' removed. */
  hidden?: string;
  /** '' a post; 'contact' the visitor's message; 'reply' emailed to them. */
  kind?: "" | "contact" | "reply" | "inbound";
  author: Author;
  mine: boolean;
  canHide: boolean;
}

/** Who sent a contact-inbox message. */
export interface ContactInfo {
  threadId: number;
  name: string;
  email: string;
  createdAt: string;
  repliedAt?: string;
  replies: number;
  /** The sender's account, when they were signed in. */
  userId?: number;
  /** They emailed back since our last reply. */
  waiting?: boolean;
  lastInboundAt?: string;
}

export interface ThreadPage {
  thread: Thread | null;
  posts: Post[];
  canReply: boolean;
  canRename?: boolean;
  /** Set on contact-inbox threads (admins only). */
  contact?: ContactInfo;
  /** Email is configured, so "Reply to sender" can send. */
  canReplySender?: boolean;
}

export interface Report {
  id: number;
  postId: number;
  threadId: number;
  thread: string;
  postBody: string;
  postHidden?: string;
  reason: string;
  createdAt: string;
  reporter: Author;
  poster: Author;
}

export interface SearchHit {
  kind: "wiki" | "thread";
  slug?: string;
  id?: number;
  title: string;
  snippet: string;
  when: string;
}

/** A failed request, with the HTTP status so pages can tell 404 from errors. */
export class CommunityError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

async function cget<T>(path: string): Promise<T> {
  const res = await fetch(path, { headers: { accept: "application/json" } });
  if (!res.ok) {
    let msg = `${res.status}`;
    try {
      msg = (await res.json()).error ?? msg;
    } catch {
      /* ignore */
    }
    throw new CommunityError(msg, res.status);
  }
  return res.json() as Promise<T>;
}

const enc = encodeURIComponent;
const ok = { ok: true } as { ok: boolean };
type Ok = typeof ok;

export const wiki = {
  list: () => cget<{ pages: WikiSummary[] }>("/api/community/wiki"),
  get: (slug: string) => cget<WikiPage>(`/api/community/wiki/${enc(slug)}`),
  save: (
    csrf: string,
    slug: string,
    title: string,
    body: string,
    summary: string,
    baseRev: number,
  ) =>
    mutate<WikiPage>(`/api/community/wiki/${enc(slug)}`, "PUT", csrf, {
      title,
      body,
      summary,
      baseRev,
    }),
  history: (slug: string) =>
    cget<{ revisions: WikiRevision[] }>(
      `/api/community/wiki/${enc(slug)}/history`,
    ),
  revision: (slug: string, rev: number) =>
    cget<{ revision: Omit<WikiRevision, "author">; html: string; author: Author }>(
      `/api/community/wiki/${enc(slug)}/rev/${rev}`,
    ),
  revert: (csrf: string, slug: string, rev: number) =>
    mutate<WikiPage>(`/api/community/wiki/${enc(slug)}/revert`, "POST", csrf, {
      rev,
    }),
  lock: (csrf: string, slug: string, locked: boolean) =>
    mutate<Ok>(`/api/community/wiki/${enc(slug)}/lock`, "POST", csrf, {
      locked,
    }),
  setAdminOnly: (csrf: string, slug: string, adminOnly: boolean) =>
    mutate<Ok>(`/api/community/wiki/${enc(slug)}/visibility`, "POST", csrf, {
      adminOnly,
    }),
  remove: (csrf: string, slug: string) =>
    mutate<Ok>(`/api/community/wiki/${enc(slug)}`, "DELETE", csrf),
};

export const forum = {
  index: () =>
    cget<{ categories: Category[]; recent: Thread[]; unansweredContacts?: number }>(
      "/api/community/forum",
    ),
  category: (slug: string, page = 0) =>
    cget<{ category: Category; threads: Thread[]; more: boolean }>(
      `/api/community/forum/c/${enc(slug)}?page=${page}`,
    ),
  newThread: (csrf: string, cat: string, title: string, body: string) =>
    mutate<Thread>(`/api/community/forum/c/${enc(cat)}`, "POST", csrf, {
      title,
      body,
    }),
  thread: (id: number) => cget<ThreadPage>(`/api/community/forum/t/${id}`),
  reply: (csrf: string, id: number, body: string) =>
    mutate<Post>(`/api/community/forum/t/${id}`, "POST", csrf, { body }),
  rename: (csrf: string, id: number, title: string) =>
    mutate<Ok>(`/api/community/forum/t/${id}`, "PATCH", csrf, { title }),
  mod: (
    csrf: string,
    id: number,
    flags: { pinned?: boolean; locked?: boolean; hidden?: boolean },
  ) => mutate<Ok>(`/api/community/forum/t/${id}/mod`, "POST", csrf, flags),
  /** Email an answer to a contact-form sender; it's also kept in the thread. */
  replySender: (csrf: string, id: number, body: string) =>
    mutate<Post>(`/api/community/forum/t/${id}/reply-sender`, "POST", csrf, {
      body,
    }),
  edit: (csrf: string, id: number, body: string) =>
    mutate<Post>(`/api/community/forum/p/${id}`, "PATCH", csrf, { body }),
  remove: (csrf: string, id: number) =>
    mutate<Ok>(`/api/community/forum/p/${id}`, "DELETE", csrf),
  restore: (csrf: string, id: number) =>
    mutate<Ok>(`/api/community/forum/p/${id}/restore`, "POST", csrf),
  report: (csrf: string, id: number, reason: string) =>
    mutate<Ok>(`/api/community/forum/p/${id}/report`, "POST", csrf, {
      reason,
    }),
  reports: () => cget<{ reports: Report[] }>("/api/community/reports"),
  resolve: (csrf: string, id: number) =>
    mutate<Ok>(`/api/community/reports/${id}/resolve`, "POST", csrf),
  node: (pubkey: string) =>
    cget<ThreadPage>(`/api/community/nodes/${enc(pubkey)}`),
  postToNode: (csrf: string, pubkey: string, body: string) =>
    mutate<Post>(`/api/community/nodes/${enc(pubkey)}`, "POST", csrf, {
      body,
    }),
};

export const community = {
  preview: (csrf: string, body: string) =>
    mutate<{ html: string }>("/api/community/preview", "POST", csrf, { body }),
  search: (q: string) =>
    cget<{ hits: SearchHit[] }>(`/api/community/search?q=${enc(q)}`),
};

/** Same rule as the server's community.Slugify. */
export function slugify(title: string): string {
  return title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 80)
    .replace(/-+$/, "");
}
