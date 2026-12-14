import { get } from './api.js';

// Pool fill, the machines, and who is signed in; shared by every page.
export const status = $state({ data: null, error: '', updated: false });

// The server version this page was loaded against; a different one later means the page's
// own code is old (a tab left open across an update) and should be reloaded.
let loadedVersion = '';

export async function refreshStatus() {
	try {
		status.data = await get('/api/status');
		status.error = '';
		const v = status.data?.version ?? '';
		if (!loadedVersion) loadedVersion = v;
		else if (v && v !== loadedVersion) status.updated = true;
	} catch (e) {
		status.error = e.message;
	}
}
