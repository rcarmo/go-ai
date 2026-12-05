import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";

const dir = import.meta.dir;
const root = resolve(dir, "../..");
const read = (path: string) => readFileSync(join(dir, path), "utf8");
function tsv(path: string, header: string) {
	const [first, ...lines] = read(path).trimEnd().split("\n");
	assert.equal(first, header, `${path}: unexpected header`);
	const width = header.split("\t").length;
	return lines.map((line, i) => {
		const fields = line.split("\t");
		assert(fields.length === width && fields.every(s => s === s.trim()), `${path}:${i + 2}: malformed TSV`);
		return fields;
	});
}

const roles = ["upstream-test", "runtime-source", "catalog-input"] as const;
const dispositions = ["mapped", "partial", "unmatched", "out-of-scope"] as const;
type Role = typeof roles[number];
type Disposition = typeof dispositions[number];
const expected = new Map<string, Role>();
for (const [path, delta] of tsv("test-inventory.tsv", "upstream_test_file\tdelta\tcorpus_state")) {
	if (delta !== "unchanged") {
		assert(!expected.has(path), `duplicate test inventory path: ${path}`);
		expected.set(path, "upstream-test");
	}
}
for (const [, , path, role] of tsv("upstream-disposition.tsv", "delta\tprevious_path\tpath\trole")) {
	if (role === "runtime-source" || role === "catalog-input") {
		assert(!expected.has(path), `duplicate expected path: ${path}`);
		expected.set(path, role);
	}
}

// A named witness must be a tracked Go test, not a grep result in another
// repository or a stale name in a note. Existence is not a coverage claim.
const names = new Map<string, string[]>();
const goTests = execFileSync("git", ["ls-files", "-z", "*_test.go"], { cwd: root, encoding: "utf8" }).split("\0").filter(Boolean);
for (const path of goTests) {
	const source = readFileSync(join(root, path), "utf8");
	for (const [, name] of source.matchAll(/^func (Test[A-Za-z0-9_]+)\(/gm)) {
		const definitions = names.get(name) ?? [];
		definitions.push(path);
		names.set(name, definitions);
	}
}
const makefile = readFileSync(join(root, "Makefile"), "utf8");
const stats = new Map(roles.map(role => [role, new Map(dispositions.map(d => [d, 0]))]));
const seen = new Set<string>();
for (const [role, path, disposition, packet, witnesses, scope, boundary] of tsv(
	"crosswalk.tsv", "role\tupstream_path\tdisposition\tevidence\tnative_witnesses\tverified_scope\tboundary",
)) {
	assert(!seen.has(path), `duplicate crosswalk path: ${path}`);
	seen.add(path);
	assert(expected.has(path) && expected.get(path) === role, `${path}: unexpected path or role ${role}`);
	assert(dispositions.includes(disposition as Disposition), `${path}: unknown disposition ${disposition}`);
	const roleStats = stats.get(role as Role)!;
	roleStats.set(disposition as Disposition, roleStats.get(disposition as Disposition)! + 1);
	for (const evidence of packet.split(";")) {
		assert(/^[a-z][a-z0-9-]*\.md$/.test(evidence) && existsSync(join(dir, evidence)), `${path}: unknown evidence packet ${evidence}`);
	}
	const hasScope = disposition === "mapped" || disposition === "partial";
	assert.equal(Boolean(witnesses && witnesses !== "-"), hasScope, `${path}: witness presence does not match ${disposition}`);
	assert.equal(Boolean(scope && scope !== "-"), hasScope, `${path}: scope presence does not match ${disposition}`);
	assert.equal(Boolean(boundary && boundary !== "-"), disposition !== "mapped", `${path}: boundary presence does not match ${disposition}`);
	if (!hasScope) continue;
	for (const witness of witnesses.split(";")) {
		if (witness === "make:check-model-regeneration") {
			assert(/^check-model-regeneration:/m.test(makefile), `${path}: missing catalog verification target`);
			continue;
		}
		const name = witness.split("/", 1)[0];
		assert.equal(names.get(name)?.length, 1, `${path}: unknown or ambiguous Go witness ${witness}`);
	}
}
assert.deepEqual([...expected.keys()].filter(path => !seen.has(path)), [], "missing crosswalk paths");
for (const [role, counts] of stats) {
	const total = [...counts.values()].reduce((sum, n) => sum + n, 0);
	console.log(`${role}: ${total} paths (${[...counts].map(([d, n]) => `${d}=${n}`).join(", ")})`);
}
console.log("Crosswalk path coverage and witness names checked. No tests executed.");
