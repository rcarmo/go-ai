import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const [before, after, mode, extra] = Bun.argv.slice(2);
assert(before && after && ["--write", "--check"].includes(mode) && !extra,
	"Usage: bun run catalog-diff.ts <pi-ai-1.7.0.tgz> <pi-ai-1.8.0.tgz> --write|--check");
const kinds = ["chat", "image", "classifier"] as const;
type Kind = (typeof kinds)[number];
type Model = { id: string; provider: string; api: string; [field: string]: unknown };
const sha256 = (bytes: Buffer) => createHash("sha256").update(bytes).digest("hex");
const upstreamAi = (receipt: string) => {
	const { npm } = JSON.parse(readFileSync(join(import.meta.dir, receipt), "utf8"));
	return npm.find((p: { name: string }) => p.name === "@earendil-works/pi-ai");
};
function canonical(value: unknown): unknown {
	if (Array.isArray(value)) return value.map(canonical);
	if (value !== null && typeof value === "object") {
		return Object.fromEntries(Object.entries(value).sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0)
			.map(([key, member]) => [key, canonical(member)]));
	}
	return value;
}
const equal = (a: unknown, b: unknown) => JSON.stringify(canonical(a)) === JSON.stringify(canonical(b));
function readCatalog(archive: string, receipt: string) {
	const expected = upstreamAi(receipt);
	const archiveBytes = readFileSync(archive);
	assert.equal(sha256(archiveBytes), expected.sha256);
	assert.equal(`sha512-${createHash("sha512").update(archiveBytes).digest("base64")}`, expected.integrity);
	const entry = (path: string) => execFileSync("tar", ["-xOzf", archive, path], { maxBuffer: 8 << 20 });
	const root = "package/dist/providers/data/";
	const manifestBytes = entry(`${root}.manifest.json`);
	const manifest = JSON.parse(manifestBytes.toString());
	assert.equal(manifest.schemaVersion, 6);
	const models = new Map<string, { kind: Kind; model: Model }>();
	for (const [file, digest] of Object.entries(manifest.files)) {
		assert.match(file, /^[a-z0-9][a-z0-9-]*\.json$/);
		const payload = entry(root + file);
		assert.equal(sha256(payload), digest, file);
		for (const [api, records] of Object.entries(JSON.parse(payload.toString()) as Record<string, Record<string, Model>>)) {
			for (const [recordKey, model] of Object.entries(records)) {
				const kind = recordKey.split(":", 1)[0] as Kind;
				assert(kinds.includes(kind), `unknown kind: ${recordKey}`);
				assert.equal(recordKey, `${kind}:${model.id}`);
				assert.equal(model.provider, file.slice(0, -5));
				assert.equal(model.api, api);
				const key = `${kind}\t${model.provider}\t${model.id}`;
				assert(!models.has(key) && !/[\r\n\t]/.test(model.id), `invalid or duplicate key: ${key}`);
				models.set(key, { kind, model });
			}
		}
	}
	return { manifest: { sha256: sha256(manifestBytes), structureHash: manifest.structureHash,
		providerFiles: Object.keys(manifest.files).length }, models };
}
const old = readCatalog(before, "../upstream-v1.7.0/inputs.json");
const next = readCatalog(after, "inputs.json");
const counts = Object.fromEntries(kinds.map(kind => [kind, { before: 0, after: 0, added: 0, removed: 0, changed: 0 }]));
for (const { kind } of old.models.values()) counts[kind].before++;
for (const { kind } of next.models.values()) counts[kind].after++;
const rows = ["change\tkind\tprovider\tid\tchanged_fields"];
for (const key of [...new Set([...old.models.keys(), ...next.models.keys()])].sort()) {
	const a = old.models.get(key);
	const b = next.models.get(key);
	const kind = (a ?? b)!.kind;
	if (!a || !b) {
		const change = a ? "removed" : "added";
		counts[kind][change]++;
		rows.push(`${change}\t${key}\t-`);
	} else if (!equal(a.model, b.model)) {
		counts[kind].changed++;
		const fields = [...new Set([...Object.keys(a.model), ...Object.keys(b.model)])].sort()
			.filter(field => !equal(a.model[field], b.model[field]));
		rows.push(`changed\t${key}\t${fields.join(",")}`);
	}
}
for (const count of Object.values(counts)) assert.equal(count.before + count.added - count.removed, count.after);
const reports = {
	"catalog-delta.tsv": rows.join("\n") + "\n",
	"catalog-counts.json": JSON.stringify({ beforeManifest: old.manifest, afterManifest: next.manifest, counts }, null, 2) + "\n",
};
for (const [file, text] of Object.entries(reports)) {
	const path = join(import.meta.dir, file);
	if (mode === "--write") writeFileSync(path, text);
	else assert.equal(readFileSync(path, "utf8"), text, `${file} is stale`);
}
console.log(JSON.stringify(counts));
