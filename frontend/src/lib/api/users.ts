import { apiFetch } from './client';

export interface User {
	id: string;
	email: string;
	name: string;
	role: string;
	createdAt: string;
	updatedAt: string;
}

export interface UserCreateData {
	email: string;
	password: string;
	name: string;
	role: string;
	weddings?: string[];
}

export async function listUsers(opts?: { limit?: number; cursor?: string }): Promise<{ users: User[]; nextCursor: string | null }> {
	const params = new URLSearchParams();
	if (opts?.limit) params.set('limit', String(opts.limit));
	if (opts?.cursor) params.set('cursor', opts.cursor);
	const qs = params.toString();
	const res = await apiFetch(`/api/users${qs ? '?' + qs : ''}`);
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to list users');
	return res.json();
}

export async function fetchAllUsers(): Promise<User[]> {
	const all: User[] = [];
	let cursor: string | undefined;
	do {
		const page = await listUsers({ limit: 100, cursor });
		all.push(...page.users);
		cursor = page.nextCursor ?? undefined;
	} while (cursor);
	return all;
}

export async function createUser(data: UserCreateData): Promise<User> {
	const res = await apiFetch('/api/users', {
		method: 'POST',
		body: JSON.stringify(data),
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to create user');
	return res.json();
}

export async function deleteUser(id: string): Promise<void> {
	const res = await apiFetch(`/api/users/${id}`, {
		method: 'DELETE',
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to delete user');
}

export async function revokeUser(id: string): Promise<void> {
	const res = await apiFetch(`/api/users/${id}/revoke`, {
		method: 'PUT',
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to revoke sessions');
}

export async function assignWeddings(userId: string, weddingIds: string[]): Promise<User> {
	const res = await apiFetch(`/api/users/${userId}/weddings`, {
		method: 'PUT',
		body: JSON.stringify({ weddings: weddingIds }),
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to assign weddings');
	return res.json();
}

export async function getUserWeddings(userId: string): Promise<{ id: string; name: string; date: string }[]> {
	const res = await apiFetch(`/api/users/${userId}/weddings`);
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to get user weddings');
	return res.json();
}

export async function resetPassword(userId: string, password: string): Promise<void> {
	const res = await apiFetch(`/api/users/${userId}/reset-password`, {
		method: 'POST',
		body: JSON.stringify({ password }),
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to reset password');
}

export async function updateRole(userId: string, role: string): Promise<User> {
	const res = await apiFetch(`/api/users/${userId}/role`, {
		method: 'PUT',
		body: JSON.stringify({ role, revokeSessions: true }),
	});
	if (!res.ok) throw new Error((await res.json().catch(() => null))?.title || 'Failed to update role');
	return res.json();
}
