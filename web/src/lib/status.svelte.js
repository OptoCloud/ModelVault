import { get } from './api.js';

// Pool fill, the machines, and who is signed in; shared by every page.
export const status = $state({ data: null, error: '' });

export async function refreshStatus() {
	try {
		status.data = await get('/api/status');
		status.error = '';
	} catch (e) {
		status.error = e.message;
	}
}
