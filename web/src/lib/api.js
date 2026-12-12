// Thin fetch wrappers: every call is same-origin JSON, as the server's gate requires.

export class ApiError extends Error {
	constructor(status, message) {
		super(message);
		this.status = status;
	}
}

async function handle(res) {
	const text = await res.text();
	let body = null;
	try {
		body = text ? JSON.parse(text) : null;
	} catch {
		body = null;
	}
	if (!res.ok) throw new ApiError(res.status, body?.error ?? text ?? res.statusText);
	return body;
}

export async function get(path, params = {}) {
	const q = new URLSearchParams(Object.entries(params).filter(([, v]) => v !== undefined && v !== ''));
	const url = q.size ? `${path}?${q}` : path;
	return handle(await fetch(url, { headers: { Accept: 'application/json' } }));
}

export async function post(path, body = {}) {
	return handle(
		await fetch(path, {
			method: 'POST',
			headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
			body: JSON.stringify(body)
		})
	);
}
