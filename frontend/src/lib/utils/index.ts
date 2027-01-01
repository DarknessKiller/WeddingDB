import { clsx, type ClassValue } from 'clsx';
import { twMerge } from 'tailwind-merge';

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function getInitials(name: string): string {
  return name
    .split(' ')
    .map(w => w[0])
    .join('')
    .slice(0, 2)
    .toUpperCase();
}

// Wedding ids are a UUID or its 22-char base64url form (padded or not), the
// forms the server decodes. Anything else in the [wid] segment could reach a
// link href as a protocol-relative path (open redirect) or escape API paths.
const WEDDING_ID_RE = /^(?:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[A-Za-z0-9_-]{22}(?:==)?)$/;

export function isValidWeddingId(wid: string): boolean {
  return WEDDING_ID_RE.test(wid);
}
