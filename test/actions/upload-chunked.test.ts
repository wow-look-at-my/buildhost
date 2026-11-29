// Behavior tests for .github/actions/lib/upload.ts.
//
// A mistake here fails publishing for every repo in the org that ships a binary larger than the advertised direct limit.
//
// The server here speaks the real session protocol from docs/uploads.md, so the assertions are about what buildhost receives.

import assert from 'node:assert';
import * as http from 'node:http';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as pathMod from 'node:path';
import * as crypto from 'node:crypto';
import { putFile, directLimit, DefaultDirectLimit, timing } from '../../.github/actions/lib/upload.ts';

timing.restartPauseMs = 1;

type Req = { method: string; url: string; headers: Record<string, string>; body: Buffer };

interface ServerOptions {
	/* */
	maxDirect: number;
	/** Bytes to drop from the Nth PATCH (1-based), simulating a cut transfer. */
	truncateChunk?: { nth: number; keep: number };
	/** Status the finalize request answers with. */
	finalizeStatus?: number;
	/** Finalizes that answer busy before another finalize consumes the session. */
	busyFinalizes?: number;
	/** The server restarts once, after this many accepted PATCHes, and forgets every session. */
	restartAfterPatches?: number;
	/** The server restarts once, when the first finalize arrives, and forgets every session. */
	restartAtFinalize?: boolean;
}

interface Harness {
	send: (method: string, urlPath: string, body?: Buffer | Blob | null, headers?: Record<string, string>) => Promise<{ status: number; text: string }>;
	requests: Req[];
	spools: Map<string, Buffer>;
	finalized: Req | null;
	close: () => Promise<void>;
}

async function start(opts: ServerOptions): Promise<Harness> {
	const requests: Req[] = [];
	const spools = new Map<string, Buffer>();
	let finalized: Req | null = null;
	let patches = 0;
	let nextID = 0;
	let busy = 0;
	let restarted = false;

	const server = http.createServer((req, res) => {
		const chunks: Buffer[] = [];
		req.on('data', (c: Buffer) => chunks.push(c));
		req.on('end', () => {
			const body = Buffer.concat(chunks);
			const url = req.url ?? '';
			const entry: Req = { method: req.method ?? '', url, headers: req.headers as Record<string, string>, body };
			requests.push(entry);
			const json = (status: number, obj: unknown) => {
				res.writeHead(status, { 'Content-Type': 'application/json' });
				res.end(JSON.stringify(obj));
			};

			if (url === '/api/v1/server-info') {
				if (opts.maxDirect <= 0) { res.writeHead(404); res.end('no such route'); return; }
				json(200, { max_direct_upload_bytes: opts.maxDirect, upload_sessions: true });
				return;
			}
			if (req.method === 'POST' && url === '/api/v1/uploads') {
				const id = `sess${++nextID}`;
				spools.set(id, Buffer.alloc(0));
				json(201, { id });
				return;
			}
			const session = /^\/api\/v1\/uploads\/([^/?]+)/.exec(url);
			if (session) {
				const id = decodeURIComponent(session[1]);
				const spool = spools.get(id);
				if (spool === undefined) { json(404, { error: 'no such session' }); return; }
				if (req.method === 'GET') { json(200, { size: spool.length }); return; }
				if (req.method === 'DELETE') { spools.delete(id); res.writeHead(204); res.end(); return; }
				const offset = Number(new URL(url, 'http://x').searchParams.get('offset'));
				if (offset !== spool.length) { json(409, { size: spool.length }); return; }
				patches++;
				const t = opts.truncateChunk;
				const kept = t && t.nth === patches ? body.subarray(0, t.keep) : body;
				spools.set(id, Buffer.concat([spool, kept]));
				json(200, { size: spool.length + kept.length });
				if (!restarted && opts.restartAfterPatches === patches) { restarted = true; spools.clear(); }
				return;
			}
			// Anything else is the artifact endpoint the publish would call.
			const sid = new URL(url, 'http://x').searchParams.get('upload_session');
			if (opts.restartAtFinalize && !restarted) { restarted = true; spools.clear(); }
			// A server that forgot the session holds no body for it, by session or by hash.
			if (opts.restartAtFinalize && (sid ? !spools.has(sid) : finalized === null)) {
				json(404, { error: sid ? 'upload session not found' : 'no such blob' });
				return;
			}
			if (opts.busyFinalizes !== undefined && sid) {
				if (busy < opts.busyFinalizes) { busy++; json(409, { error: 'upload session busy' }); return; }
				spools.delete(sid);
				json(404, { error: 'upload session not found' });
				return;
			}
			finalized = entry;
			res.writeHead(opts.finalizeStatus ?? 201, { 'Content-Type': 'application/json' });
			res.end(JSON.stringify({ ok: true }));
		});
	});

	await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
	const port = (server.address() as { port: number }).port;
	const base = `http://127.0.0.1:${port}`;

	const send = async (method: string, urlPath: string, body?: Buffer | Blob | null, headers?: Record<string, string>) => {
		const h: Record<string, string> = { Authorization: 'Bearer t', ...(headers ?? {}) };
		if (body) h['Content-Type'] = 'application/octet-stream';
		const resp = await fetch(`${base}${urlPath}`, { method, headers: h, body: body ?? undefined });
		return { status: resp.status, text: await resp.text() };
	};

	return {
		send, requests, spools,
		get finalized() { return finalized; },
		close: () => new Promise<void>((resolve) => server.close(() => resolve())),
	} as Harness;
}

const warnings: string[] = [];
const core = { info: () => {}, warning: (m: string) => warnings.push(m) };

// This is a fixture on disk. The fixture is read back through the same
// fd-per-chunk Body the publish composite builds. The test exercises that
// shape rather than a fake one.
function writeFixture(name: string, size: number) {
	const dir = fs.mkdtempSync(pathMod.join(os.tmpdir(), 'upload-test-'));
	const bytes = crypto.randomBytes(size);
	const p = pathMod.join(dir, name);
	fs.writeFileSync(p, bytes);
	const sum = crypto.createHash('sha256').update(bytes).digest('hex');
	const body = {
		size: fs.statSync(p).size,
		sha256: sum,
		read: (offset: number, length: number): Buffer => {
			const buf = Buffer.allocUnsafe(length);
			const fd = fs.openSync(p, 'r');
			try { fs.readSync(fd, buf, 0, length, offset); } finally { fs.closeSync(fd); }
			return buf;
		},
	};
	return { path: p, sum, bytes, body };
}

async function main(): Promise<void> {
	// --- a file inside the advertised limit keeps the direct PUT ------

	{
		const h = await start({ maxDirect: 1 << 20 });
		const f = writeFixture('small_linux_amd64', 4096);
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a?kind=binary', body: f.body, directLimit: 1 << 20 });
		assert.strictEqual(r.status, 201);
		assert.strictEqual(h.requests.length, 1, 'a small file opens no session');
		assert.strictEqual(h.requests[0].method, 'PUT');
		assert.strictEqual(h.requests[0].url, '/api/v1/a?kind=binary');
		assert.ok(h.requests[0].body.equals(f.bytes), 'the direct PUT carries the file');
		await h.close();
	}

	// --- a file past the limit is assembled through a session ---------------

	{
		const h = await start({ maxDirect: 1000 });
		const f = writeFixture('big_linux_amd64', 5000);
		const r = await putFile(h.send, core, {
			urlPath: '/api/v1/a?kind=binary', body: f.body, chunkSize: 1024,
			headers: { 'X-Artifact-Filename': 'go-toolchain' },
		});
		assert.strictEqual(r.status, 201);

		const patches = h.requests.filter((q) => q.method === 'PATCH');
		assert.strictEqual(patches.length, 5, '5000 bytes in 1024-byte chunks');
		assert.deepStrictEqual(patches.map((q) => new URL(q.url, 'http://x').searchParams.get('offset')),
			['0', '1024', '2048', '3072', '4096']);

		const spool = [...h.spools.values()][0];
		assert.ok(spool.equals(f.bytes), 'the reassembled spool is the file');

		const fin = h.finalized!;
		assert.strictEqual(fin.method, 'PUT');
		assert.strictEqual(fin.body.length, 0, 'finalize sends an empty body');
		const q = new URL(fin.url, 'http://x').searchParams;
		assert.strictEqual(q.get('kind'), 'binary', 'the original query survives');
		assert.strictEqual(q.get('upload_session'), [...h.spools.keys()][0]);
		assert.strictEqual(q.get('upload_sha256'), f.sum);
		assert.strictEqual(fin.headers['x-artifact-filename'], 'go-toolchain', 'per-artifact headers survive');
		await h.close();
	}

	// --- a cut chunk resumes from the size the server committed -------------

	{
		const h = await start({ maxDirect: 1000, truncateChunk: { nth: 2, keep: 300 } });
		const f = writeFixture('resume_linux_amd64', 5000);
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 201);
		const spool = [...h.spools.values()][0];
		assert.ok(spool.equals(f.bytes), 'the partially delivered chunk is completed, not restarted');
		const offsets = h.requests.filter((q) => q.method === 'PATCH')
			.map((q) => Number(new URL(q.url, 'http://x').searchParams.get('offset')));
		assert.ok(offsets.includes(1324), `resumes at the committed size, got ${offsets.join(',')}`);
		await h.close();
	}

	// --- a refused finalize releases the session ----------------------------

	{
		const h = await start({ maxDirect: 1000, finalizeStatus: 409 });
		const f = writeFixture('refused_linux_amd64', 3000);
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 409, 'the endpoint status is returned, not thrown');
		assert.strictEqual(h.spools.size, 0, 'the spool is aborted rather than left to the sweeper');
		await h.close();
	}

	// --- a finalize that finds another running waits for it ------------

	{
		const h = await start({ maxDirect: 1000, busyFinalizes: 1 });
		const f = writeFixture('busy_linux_amd64', 3000);
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a?kind=binary', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 201, 'the busy finalize ends in the stored artifact');
		const q = new URL(h.finalized!.url, 'http://x').searchParams;
		assert.strictEqual(q.get('upload_session'), null, 'the last request is a hash reference');
		assert.strictEqual(q.get('upload_sha256'), f.sum);
		assert.strictEqual(q.get('kind'), 'binary', 'the original query survives');
		assert.ok(warnings.some((w) => w.includes('busy with another finalize')), 'the wait is named');
		await h.close();
	}

	// --- a session the server forgot between chunks starts again ------------

	{
		const h = await start({ maxDirect: 1000, restartAfterPatches: 2 });
		const f = writeFixture('restart_linux_amd64', 5000);
		warnings.length = 0;
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a?kind=binary', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 201, 'the upload ends in the stored artifact');
		assert.strictEqual(h.requests.filter((q) => q.method === 'POST').length, 2, 'the body goes again in a second session');
		const sid = new URL(h.finalized!.url, 'http://x').searchParams.get('upload_session')!;
		assert.ok(h.spools.get(sid)!.equals(f.bytes), 'the second session holds the whole file');
		const offsets = h.requests.filter((q) => q.method === 'PATCH')
			.map((q) => new URL(q.url, 'http://x').searchParams.get('offset'));
		assert.deepStrictEqual(offsets, ['0', '1024', '2048', '0', '1024', '2048', '3072', '4096'], 'the second session starts at the first byte');
		assert.ok(warnings.some((w) => w.includes('is gone from the server')), 'the restart is named');
		await h.close();
	}

	// --- a session the server forgot before the finalize starts again -------

	{
		const h = await start({ maxDirect: 1000, restartAtFinalize: true });
		const f = writeFixture('restart_finalize_linux_amd64', 3000);
		warnings.length = 0;
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 201, 'the upload ends in the stored artifact');
		assert.strictEqual(h.requests.filter((q) => q.method === 'POST').length, 2, 'the body goes again in a second session');
		const sid = new URL(h.finalized!.url, 'http://x').searchParams.get('upload_session')!;
		assert.ok(h.spools.get(sid)!.equals(f.bytes), 'the second session holds the whole file');
		assert.ok(warnings.some((w) => w.includes('is gone from the server')), 'the restart is named');
		await h.close();
	}


	{
		const h = await start({ maxDirect: 1000, finalizeStatus: 404 });
		const f = writeFixture('missing_linux_amd64', 3000);
		const r = await putFile(h.send, core, { urlPath: '/api/v1/a', body: f.body, chunkSize: 1024 });
		assert.strictEqual(r.status, 404, 'the endpoint status is returned, and the upload does not start again');
		assert.strictEqual(h.requests.filter((q) => q.method === 'POST').length, 1, 'a single session');
		assert.strictEqual(h.spools.size, 0, 'the session is aborted');
		await h.close();
	}

	// --- a Body that under-delivers is refused, never appended -------------

	{
		const h = await start({ maxDirect: 1000 });
		const f = writeFixture('short_linux_amd64', 5000);
		// Drops the last byte of every chunk.
		const short = { ...f.body, read: (o: number, n: number) => f.body.read(o, n).subarray(0, n - 1) };
		await assert.rejects(
			putFile(h.send, core, { urlPath: '/api/v1/a', body: short, chunkSize: 1024 }),
			/read 1023 bytes at offset 0, wanted 1024/,
		);
		assert.strictEqual(h.requests.filter((q) => q.method === 'PATCH').length, 0, 'nothing is appended');
		assert.strictEqual(h.spools.size, 0, 'the session is aborted');
		await h.close();
	}

	// --- an unreadable server-info falls back, it never guesses unlimited ---

	{
		const h = await start({ maxDirect: 0 });
		warnings.length = 0;
		assert.strictEqual(await directLimit(h.send, core), DefaultDirectLimit);
		assert.strictEqual(DefaultDirectLimit, 95 << 20, 'matches the server default');
		assert.strictEqual(warnings.length, 1, 'the fallback is reported, never silent');
		await h.close();
	}

	console.log('upload: all checks passed');
}

main().catch((e) => { console.error(e); process.exit(1); });
