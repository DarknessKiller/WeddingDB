import { error } from '@sveltejs/kit';
import type { PageLoad } from './$types';
import { isValidWeddingId } from '#lib/utils/index.ts';

// The kiosk builds API paths and the pedestal image URL from the [wid]
// segment; refuse ids the server could not have issued.
export const load: PageLoad = ({ params }) => {
  if (!isValidWeddingId(params.wid)) {
    error(404, 'Not found');
  }
  return {};
};
