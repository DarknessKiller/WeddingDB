import { writable } from 'svelte/store';
import type { BanquetTable, Guest } from '#lib/types/index.ts';

// Selected guest for drawer
export const selectedGuest = writable<Guest | null>(null);
export const isDrawerOpen = writable(false);
export const drawerStartEditing = writable(false);
export const drawerCreateMode = writable(false);

// Wedding table list, loaded once by the layout for the drawer and pages.
// `failed` marks a list that never loaded, so an empty list is not read as "no tables".
export const weddingTables = writable<{ wid: string; tables: BanquetTable[]; failed?: boolean }>({ wid: '', tables: [] });

// Toast notifications
export interface Toast {
  id: string;
  message: string;
  type: 'success' | 'error' | 'info';
}
export const toasts = writable<Toast[]>([]);

export function addToast(message: string, type: Toast['type'] = 'info') {
  const id = Math.random().toString(36).slice(2);
  toasts.update(t => [...t, { id, message, type }]);
  setTimeout(() => {
    toasts.update(t => t.filter(toast => toast.id !== id));
  }, type === 'error' ? 8000 : 3500);
}

// Sidebar state
export const sidebarCollapsed = writable(false);

// Tokens live in sessionStorage: a reload keeps the session, closing the tab ends it.
// localStorage would keep a refresh token at rest long after the browser is closed;
// the backend has no cookie-backed session to resume one.
const AUTH_KEY = 'weddingdb_session';

type StoredAuth = { accessToken: string; refreshToken: string; role: string; name: string };

function readStoredAuth(): StoredAuth | null {
  if (typeof sessionStorage === 'undefined') return null;
  try {
    return JSON.parse(sessionStorage.getItem(AUTH_KEY) ?? 'null');
  } catch {
    return null;
  }
}

function writeStoredAuth(auth: StoredAuth | null) {
  if (typeof sessionStorage === 'undefined') return;
  try {
    if (auth) sessionStorage.setItem(AUTH_KEY, JSON.stringify(auth));
    else sessionStorage.removeItem(AUTH_KEY);
  } catch {}
}

// Older builds persisted tokens in localStorage; drop them so the durable store holds none.
if (typeof localStorage !== 'undefined') {
  try {
    localStorage.removeItem('weddingdb_access_token');
    localStorage.removeItem('weddingdb_refresh_token');
  } catch {}
}

const stored = readStoredAuth();
let _accessToken: string | null = stored?.accessToken ?? null;
let _refreshToken: string | null = stored?.refreshToken ?? null;
let _role: string | null = stored?.role ?? null;
let _name: string | null = stored?.name ?? null;

export function getAuth() {
  return { accessToken: _accessToken, refreshToken: _refreshToken, role: _role, name: _name };
}

export function setAuth(access: string, refresh: string, r: string, n: string) {
  _accessToken = access;
  _refreshToken = refresh;
  _role = r;
  _name = n;
  writeStoredAuth({ accessToken: access, refreshToken: refresh, role: r, name: n });
}

export function clearAuth() {
  _accessToken = null;
  _refreshToken = null;
  _role = null;
  _name = null;
  writeStoredAuth(null);
}

// Show seat numbers setting. Shared so every page reacts without a reload, and
// mirrored to localStorage so a kiosk/preview tab in the same browser updates too.
export const showSeatNumbers = writable(false);

const seatNumbersKey = (wid: string) => `weddingdb_show_seat_numbers_${wid}`;
let currentWid = '';


export function setShowSeatNumbers(wid: string, value: boolean) {
	currentWid = wid;
	showSeatNumbers.set(value);
	try {
		localStorage.setItem(seatNumbersKey(wid), value ? '1' : '0');
	} catch {}
}

if (typeof window !== 'undefined') {
	window.addEventListener('storage', (e) => {
		if (e.key === seatNumbersKey(currentWid)) showSeatNumbers.set(e.newValue !== '0');
	});
}
