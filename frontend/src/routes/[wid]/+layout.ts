import { error } from '@sveltejs/kit';
import type { LayoutLoad } from './$types';
import { isValidWeddingId } from '#lib/utils/index.ts';

// The [wid] segment is interpolated into every nav href and API path, so an
// unchecked value like "//evil.com" would render as an off-site link. Reject
// anything the server could not have issued before the shell renders.
export const load: LayoutLoad = ({ params }) => {
  if (!isValidWeddingId(params.wid)) {
    error(404, 'Not found');
  }
  return {
    wid: params.wid
  };
};
