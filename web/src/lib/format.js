export function bytes(n) {
	if (n == null || isNaN(n)) return '–';
	const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
	let i = 0;
	let v = Number(n);
	while (v >= 1024 && i < u.length - 1) {
		v /= 1024;
		i++;
	}
	return `${v.toFixed(i === 0 ? 0 : v < 10 ? 2 : 1)} ${u[i]}`;
}

export function pct(f) {
	return `${(f * 100).toFixed(1)}%`;
}

export function count(n) {
	if (n == null) return '–';
	if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
	if (n >= 1e3) return `${(n / 1e3).toFixed(1)}k`;
	return String(n);
}

export function ago(iso) {
	if (!iso) return '';
	const s = (Date.now() - new Date(iso).getTime()) / 1000;
	if (s < 90) return 'just now';
	if (s < 5400) return `${Math.round(s / 60)} min ago`;
	if (s < 129600) return `${Math.round(s / 3600)} h ago`;
	return `${Math.round(s / 86400)} d ago`;
}

export const verdictLabel = {
	fits: 'fits in VRAM',
	'expert-offload': 'runs, experts in RAM',
	'cpu-offload': 'runs slowly, spills to CPU',
	'wont-run': "won't run",
	'n/a': 'no weights'
};

export const verdictShort = {
	fits: 'fits',
	'expert-offload': 'runs',
	'cpu-offload': 'slow',
	'wont-run': "won't run",
	'n/a': '–'
};

export const verdictHelp = {
	fits: 'Everything in graphics memory: full speed',
	'expert-offload': 'Mixture of experts: shared layers on the GPU, experts in system RAM; still quick',
	'cpu-offload': 'Does not fit in graphics memory; the rest runs on the CPU, several times slower',
	'wont-run': 'Needs more than graphics memory plus system RAM',
	'n/a': 'No weight files picked'
};

// GGUF quant label from a file name: Qwen-Q4_K_M-00001-of-00002.gguf -> Q4_K_M
export function quant(path) {
	const name = path.slice(path.lastIndexOf('/') + 1); // Q4_K_M/x-Q4_K_M-00001-of-00002.gguf
	const m = name.match(/(?:^|[-_.])((?:I?Q\d+_[A-Z0-9_]+|I?Q\d+|F16|BF16|F32|MXFP4|UD-[A-Z0-9_]+))(?:[-_.]|$)/i);
	return m ? m[1].toUpperCase() : '';
}

// GGUF variant key, matching the server's grouping: directory + base name without shard suffix
export function variantKey(path) {
	const dir = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '.';
	const base = path.slice(path.lastIndexOf('/') + 1).toLowerCase().replace(/\.gguf$/, '');
	return `${dir}/${base.replace(/-\d{5}-of-\d{5}$/, '')}`;
}
