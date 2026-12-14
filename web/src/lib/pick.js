// What to download from a Hugging Face repo, in plain choices, with one recommended.
// The memory verdicts mirror the server's (internal/fit): weights x 1.15 placed on each of the
// user's machines.
import { quant, variantKey } from './format.js';

export const HEADROOM = 1.15;
const OS_RESERVE = 8 * 2 ** 30;
const MOE_DEFAULT = 0.15;

// fitOn places weights on one machine: fits (all in VRAM), expert-offload (an MoE with its
// experts in RAM, still quick), cpu-offload (spills, slow), wont-run.
export function fitOn(weightBytes, moe, active, t) {
	if (!weightBytes) return 'n/a';
	const need = weightBytes * HEADROOM;
	if (need <= t.vram_bytes) return 'fits';
	if (need > t.vram_bytes + t.ram_bytes - OS_RESERVE) return 'wont-run';
	if (moe) {
		const a = active > 0 && active < 1 ? active : MOE_DEFAULT;
		if (need * a * 2 <= t.vram_bytes) return 'expert-offload';
	}
	return 'cpu-offload';
}

// Memory to spare (negative: short) under the limit that decided the verdict.
export function marginOn(weightBytes, verdict, t) {
	const need = weightBytes * HEADROOM;
	if (verdict === 'fits') return t.vram_bytes - need;
	if (verdict === 'n/a') return 0;
	return t.vram_bytes + t.ram_bytes - OS_RESERVE - need;
}

export const verdicts = (weightBytes, moe, active, targets) =>
	targets.map((t) => {
		const verdict = fitOn(weightBytes, moe, active, t);
		return { target: t.name, verdict, margin_bytes: marginOn(weightBytes, verdict, t) };
	});

const quick = (v) => v === 'fits' || v === 'expert-offload';
const runs = (v) => quick(v) || v === 'cpu-offload';

// Bits per weight from a quant label: Q4_K_M 4, IQ3_XXS 3, UD-Q4_K_XL 4, BF16 16, MXFP4 4.
export function bitsOf(label) {
	const u = label.toUpperCase();
	if (u.includes('F32')) return 32;
	if (u.includes('F16')) return 16;
	if (u.includes('MXFP4')) return 4;
	const m = u.match(/Q(\d+)/);
	return m ? Number(m[1]) : 0;
}

export function plainQuality(bits) {
	if (bits >= 16) return 'Original, uncompressed';
	if (bits >= 8) return 'Near original';
	if (bits >= 6) return 'High quality';
	if (bits >= 5) return 'Better';
	if (bits >= 4) return 'Balanced';
	if (bits >= 3) return 'Small, some quality loss';
	if (bits >= 1) return 'Tiny, clearly worse';
	return '';
}

const isGGUF = (p) => p.toLowerCase().endsWith('.gguf');
const base = (p) => p.slice(p.lastIndexOf('/') + 1);

// Helper files that ride along with a model but are not a size of it: vision projectors,
// draft heads for speculative decoding, importance matrices, memory modules. Same rule as the
// server's catalog.AuxKind (internal/catalog).
const AUX_DIR = /(^|\/)(mtp|engram|eagle[^/]*)\//i;
const AUX_NAME = /^(mtp[-_.]|eagle|dflash)|imatrix|mmproj/i;
export function auxLabel(p) {
	const d = p.match(AUX_DIR);
	if (d) return d[2].toLowerCase() + '/';
	const b = base(p);
	if (!AUX_NAME.test(b)) return '';
	const l = b.toLowerCase();
	return ['mmproj', 'mtp', 'eagle', 'dflash', 'imatrix'].find((k) => l.includes(k)) ?? 'aux';
}

const ADDON_TEXT = {
	mmproj: 'Let it see images (vision adapter)',
	mtp: 'Draft head for faster generation (MTP)',
	dflash: 'Draft head for faster generation (DFlash)',
	eagle: 'Draft head for faster generation (EAGLE)',
	imatrix: 'Importance matrix (only for making your own quants)',
	engram: 'Engram table at another precision (each quant already carries one; swap with --ple)'
};
const BIG = 50 * 1024 * 1024;

// Add-ons, one checkbox each, with a precision to choose where several are offered (Q8_0 if
// there is one, F16 for vision adapters, else the smallest). Small docs next to them ride along
// with every pick anyway.
export function addons(files) {
	const groups = new Map();
	for (const f of files) {
		const l = auxLabel(f.path);
		if (!l || (!f.weight && f.size < BIG)) continue;
		const b = base(f.path).toLowerCase();
		const kind = ['mtp', 'dflash', 'eagle'].find((k) => b.startsWith(k)) ?? l.replace(/\/$/, '').replace(/\d+$/, '');
		const key = l.endsWith('/') ? `${l}${kind}` : kind;
		const g = groups.get(key) ?? { key, kind, variants: new Map() };
		const q = quant(f.path) || base(f.path);
		const v = g.variants.get(q) ?? { label: q, paths: [], size: 0 };
		v.paths.push(f.path);
		v.size += f.size;
		g.variants.set(q, v);
		groups.set(key, g);
	}
	return [...groups.values()].map((g) => {
		const variants = [...g.variants.values()].sort((a, b) => a.size - b.size);
		const pref = g.kind === 'mmproj' ? /^F16$/ : /^Q8_0$/;
		const sel = (variants.find((v) => pref.test(v.label)) ?? variants[0]).label;
		return { key: g.key, text: ADDON_TEXT[g.kind] ?? `${g.kind} files`, variants, sel, on: g.kind === 'mmproj' };
	});
}

export const addonVariant = (a, sel) => a.variants.find((v) => v.label === sel) ?? a.variants[0];

// One GGUF quant (possibly in shards) per variant, fewest bits first (size is no guide for
// gpt-oss, whose quants are all about the same size). With the parameter count known, a file
// far smaller than params x bits is not the model (a 1.6 GiB "BF16" of a 20B) and is left out.
export function ggufVariants(files, params = 0) {
	const m = new Map();
	for (const f of files) {
		if (!isGGUF(f.path) || auxLabel(f.path)) continue;
		const k = variantKey(f.path);
		const label = quant(f.path) || k.split('/').pop();
		const v = m.get(k) ?? { key: k, label, bits: bitsOf(label), paths: [], size: 0 };
		v.paths.push(f.path);
		v.size += f.size;
		m.set(k, v);
	}
	const plausible = (v) => !params || !v.bits || v.size >= 0.35 * ((params * v.bits) / 8);
	return [...m.values()].filter(plausible).sort((a, b) => a.bits - b.bits || a.size - b.size);
}

// The usual pick first; Q4_K_M is the common balance of size and quality.
const PREFER = [/^Q4_K_M$/, /^UD-Q4_K_XL$/, /^Q4_K_XL$/, /^MXFP4/, /^IQ4_XS$/, /^Q4_K_S$/, /^Q4_0$/, /^Q5_K_M$/, /^Q6_K$/, /^Q8_0$/];

// The usual quant that runs quickly on the first (biggest) machine; failing that, one that runs
// at all somewhere; failing that, the smallest.
export function recommendVariant(variants, extra, moe, active, targets) {
	const on = (v, t) => fitOn(v.size + extra, moe, active, t);
	const tiers = [
		(v) => targets.length > 0 && quick(on(v, targets[0])),
		(v) => targets.some((t) => runs(on(v, t)))
	];
	for (const ok of tiers) {
		for (const re of PREFER) {
			const v = variants.find((v) => re.test(v.label) && ok(v));
			if (v) return v;
		}
		const fitting = variants.filter(ok);
		if (fitting.length) return fitting[fitting.length - 1];
	}
	return variants[0] ?? null;
}

// Copies of the same weights in other runtimes' formats: not what PyTorch / diffusers / vLLM load.
const OTHER_RUNTIME = /(^|\/)(onnx|openvino|coreml|flax|tf|tensorflow|tflite|mlx|executorch)(\/|$)/i;
const COPIES = /^(original|metal)\//i;
const TRAINING = /(^|\/)(optimizer|training_args|scheduler\.pt|rng_state)/i;

// Small files every pick wants: configs, tokenizer, licence, card. Given the quant picked,
// small files that describe other quants (bartowski's layouts/) are left out.
export function smallFiles(files, keepQuant = '') {
	return files
		.filter((f) => !f.weight && f.size < 50 * 1024 * 1024)
		.map((f) => f.path)
		.filter((p) => {
			if (!keepQuant) return true;
			const q = quant(p);
			return !q || q === keepQuant.toUpperCase();
		});
}

// A diffusers repo often also ships the model as single files at the top (what ComfyUI and
// similar load): then those are the pick, minus LoRAs and same-size copies (SDXL's _0.9vae).
function singleFileCheckpoint(files) {
	if (!files.some((f) => f.path === 'model_index.json')) return null;
	const top = files
		.filter((f) => !f.path.includes('/') && f.path.endsWith('.safetensors') && !/lora/i.test(f.path))
		.sort((a, b) => a.path.length - b.path.length);
	const seen = new Set();
	const keep = top.filter((f) => !seen.has(f.size) && seen.add(f.size));
	return keep.length ? keep.map((f) => f.path) : null;
}

// The weights a normal loader reads: safetensors when there are any, else the PyTorch files.
// Where both name.safetensors and name.fp16.safetensors exist, the fp16 copy is enough.
export function standardWeights(files) {
	const single = singleFileCheckpoint(files);
	if (single) return single;
	let w = files.filter((f) => f.weight && !isGGUF(f.path) && !auxLabel(f.path) && !OTHER_RUNTIME.test(f.path) && !TRAINING.test(f.path));
	// gpt-oss and Llama keep extra copies of the weights in original/ (and metal/): one copy is
	// enough, unless that is the only one.
	const top = w.filter((f) => !COPIES.test(f.path));
	if (top.length) w = top;
	const st = w.filter((f) => f.path.endsWith('.safetensors'));
	let pick = st.length ? st : w.filter((f) => /\.(bin|pt|pth|ckpt)$/.test(f.path));
	const variantRe = /\.(fp16|bf16)(?=\.safetensors$)/;
	const half = new Set(pick.filter((f) => variantRe.test(f.path)).map((f) => f.path.replace(variantRe, '')));
	pick = pick.filter((f) => !half.has(f.path));
	// Mistral ships consolidated.safetensors next to the sharded model-*.safetensors.
	if (pick.some((f) => /(^|\/)model[^/]*\.safetensors$/.test(f.path))) {
		pick = pick.filter((f) => !/(^|\/)consolidated[^/]*\.safetensors$/.test(f.path));
	}
	return pick.map((f) => f.path);
}
