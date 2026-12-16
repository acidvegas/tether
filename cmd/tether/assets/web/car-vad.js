// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/car-vad.js
// Car mode's neural speech detector (detector B): Silero v5 through vad-web and onnxruntime-web, served
// from vendor/vad (versions and sums in its README). Hands-free listening uses it with "Speech
// detection: Auto"; the level detector in car.js is the fallback. None of it loads until car mode comes
// on with Auto (see prefetchVAD), so the ~14 MB of model and runtime cost nothing otherwise.

'use strict';

const VAD_BASE = '/vendor/vad/';

const detectorMode = () => detectorModeOf(localStorage.getItem('tether.car.detector'));

// The bundle carries vad-web and the onnxruntime it was built with; it loads the runtime's
// WebAssembly from VAD_BASE itself. Added once: a failed load stays failed for the visit.
let vadBundle = null;
function loadVAD() {
	vadBundle ??= new Promise((resolve, reject) => {
		const s = document.createElement('script');
		s.src = VAD_BASE + 'bundle.min.js';
		s.onload = () => (window.vad?.MicVAD ? resolve(window.vad) : reject(new Error('the speech model script has no MicVAD')));
		s.onerror = () => reject(new Error('the speech model script did not load'));
		document.head.append(s);
	});
	return vadBundle;
}

// The files Silero needs besides the bundle: its audio worklet, the model, and the runtime's WebAssembly
// with its glue.
const VAD_FILES = ['vad.worklet.bundle.min.js', 'silero_vad_v5.onnx', 'ort-wasm-simd-threaded.mjs', 'ort-wasm-simd-threaded.wasm'];

// Fetches them once, when hands-free car mode comes on with Auto, so the service worker keeps them (see
// vadFile in sw.js) and the first listen doesn't wait on a cold ~14 MB load. The mic isn't touched.
let vadPrefetched = false;
function prefetchVAD() {
	if (vadPrefetched) return;
	vadPrefetched = true;
	const at = performance.now();
	const get = (f) => fetch(VAD_BASE + f).then((r) => (r.ok ? r.blob() : Promise.reject(new Error(`${f}: HTTP ${r.status}`))));
	loadVAD().then(() => Promise.all(VAD_FILES.map(get))).then(
		() => clog('detector B files fetched in', `${Math.round(performance.now() - at)}ms`),
		(x) => { vadPrefetched = false; clog('detector B prefetch failed', x.message || String(x)); }, // tried again next time car mode comes on
	);
}

// Starts Silero on the mic stream, in the listen's own audio context, and calls onEvent with 'start'
// (speech held for a few frames) and 'end' (then a long enough pause). vad-web only takes a
// MediaStream, so it hears the raw mic rather than the band-passed node (filtered); Silero is trained
// on raw audio. onFrame gets each frame's speech probability. Resolves with { name, stop } once it's
// listening; rejects if it can't load or start, or with a TimeoutError if it isn't ready in NEURAL.loadMs
// (the load goes on, so a later listen finds it further along). localStorage tether.car.vadfail=1 makes
// it fail, to try the fallback.
function startNeuralVAD(stream, ctx, filtered, onEvent, onFrame) {
	let stopped = false, mic = null, timer = 0;
	const stop = () => {
		if (stopped) return;
		stopped = true;
		mic?.destroy().catch(() => {});
	};
	const ready = (async () => {
		if (localStorage.getItem('tether.car.vadfail') === '1') throw new Error('made to fail (tether.car.vadfail)');
		const vad = await loadVAD();
		const base = new URL(VAD_BASE, location.href).href; // absolute, so the runtime sees its files are same-origin
		const m = await vad.MicVAD.new({
			...neuralOptions(),
			baseAssetPath: base,
			onnxWASMBasePath: base,
			ortConfig: (ort) => { ort.env.wasm.numThreads = 1; ort.env.logLevel = 'error'; }, // no workers or SharedArrayBuffer
			audioContext: ctx, // not its own, so it leaves closing it to car.js
			getStream: async () => stream,
			pauseStream: async () => {}, // the recording shares the mic: only car.js stops its tracks
			resumeStream: async () => stream,
			onSpeechRealStart: () => { if (!stopped) onEvent('start'); },
			onSpeechEnd: () => { if (!stopped) onEvent('end'); },
			onFrameProcessed: (p) => { if (!stopped) onFrame?.(p.isSpeech); },
		});
		mic = m;
		if (stopped) m.destroy().catch(() => {}); // stopped or timed out while it loaded
		return { name: 'B', stop };
	})();
	ready.catch(() => {}); // after a timeout nobody waits on it
	const late = new Promise((_, reject) => {
		timer = setTimeout(() => { const x = new Error(`not ready in ${NEURAL.loadMs} ms`); x.name = 'TimeoutError'; reject(x); }, NEURAL.loadMs);
	});
	return Promise.race([ready, late]).finally(() => clearTimeout(timer)).catch((x) => { stop(); throw x; });
}
