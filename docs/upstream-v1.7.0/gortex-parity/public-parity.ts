// Public-surface parity: resolve upstream package.json entrypoints -> exported names (following
// re-export chains), locate their definitions in the Gortex graph, then match to go-ai Go symbols.
import { readFileSync, existsSync, writeFileSync, readdirSync } from "fs";
import { dirname, join, resolve } from "path";

const U = "/tmp/go-ai/upstream-pi-v170";
const unesc = (s: string) => s.replace(/&#34;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&").replace(/&#39;/g, "'");
type Node = { id: string; name: string; kind: string; file: string; lang: string; meta: any; line: number };
function parse(path: string) {
  const xml = readFileSync(path, "utf8");
  const nodes: Node[] = [], edges: { src: string; dst: string; kind: string }[] = [];
  for (const m of xml.matchAll(/<node id="([^"]*)">([\s\S]*?)<\/node>/g)) {
    const d: Record<string, string> = {};
    for (const x of m[2].matchAll(/<data key="([^"]+)">([\s\S]*?)<\/data>/g)) d[x[1]] = unesc(x[2]);
    let meta: any = {}; try { meta = d.node_meta ? JSON.parse(d.node_meta) : {}; } catch {}
    nodes.push({ id: unesc(m[1]), name: d.name ?? "", kind: d.kind ?? "", file: d.file_path ?? "", lang: d.language ?? "", meta, line: +(d.start_line ?? 0) });
  }
  for (const m of xml.matchAll(/<edge [^>]*source="([^"]*)" target="([^"]*)"[^>]*>([\s\S]*?)<\/edge>/g)) {
    const k = /<data key="edge_kind">([^<]*)<\/data>/.exec(m[3]);
    edges.push({ src: unesc(m[1]), dst: unesc(m[2]), kind: k ? k[1] : "" });
  }
  return { nodes, edges };
}

// ---- 1. Resolve public names from entrypoints ----
function entryFiles(pkg: string): string[] {
  const pj = JSON.parse(readFileSync(`${U}/packages/${pkg}/package.json`, "utf8"));
  const out: string[] = [];
  for (const [key, v] of Object.entries<any>(pj.exports ?? {})) {
    if (key === "./package.json") continue;
    let src: string | undefined = typeof v === "object" ? v.source : undefined;
    const target = typeof v === "string" ? v : v.import ?? v.default ?? v.types;
    if (!src && target) src = target.replace(/^\.\/dist\//, "./src/").replace(/\.d\.ts$|\.js$/, ".ts");
    if (!src) continue;
    if (src.includes("*")) {
      const dir = join(`${U}/packages/${pkg}`, dirname(src));
      if (existsSync(dir)) for (const f of readdirSync(dir)) if (f.endsWith(".ts") && !f.endsWith(".d.ts")) out.push(join(dir, f));
    } else out.push(resolve(`${U}/packages/${pkg}`, src));
  }
  return out.filter(existsSync);
}
const resolveMod = (from: string, spec: string): string | null => {
  if (!spec.startsWith(".")) return null;
  let p = resolve(dirname(from), spec);
  for (const c of [p, p.replace(/\.js$/, ".ts"), p + ".ts", join(p, "index.ts")]) if (existsSync(c) && c.endsWith(".ts")) return c;
  return null;
};
// returns map publicName -> {file, original}
function exportsOf(file: string, seen = new Set<string>()): Map<string, { file: string; name: string }> {
  const res = new Map<string, { file: string; name: string }>();
  if (seen.has(file)) return res; seen.add(file);
  const src = readFileSync(file, "utf8").replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");
  for (const m of src.matchAll(/export\s+(?:type\s+)?\{([^}]*)\}\s*from\s*["']([^"']+)["']/g)) {
    const target = resolveMod(file, m[2]);
    for (let part of m[1].split(",")) {
      part = part.trim().replace(/^type\s+/, ""); if (!part) continue;
      const [orig, alias] = part.split(/\s+as\s+/).map((s) => s.trim());
      if (target) { const inner = exportsOf(target, new Set(seen)); res.set(alias ?? orig, inner.get(orig) ?? { file: target, name: orig }); }
      else res.set(alias ?? orig, { file: "external:" + m[2], name: orig });
    }
  }
  for (const m of src.matchAll(/export\s+\*\s+from\s*["']([^"']+)["']/g)) {
    const t = resolveMod(file, m[1]); if (t) for (const [k, v] of exportsOf(t, new Set(seen))) res.set(k, v);
  }
  for (const m of src.matchAll(/export\s+(?:declare\s+)?(?:default\s+)?(?:abstract\s+)?(?:async\s+)?(?:function\*?|class|interface|type|const|let|var|enum)\s+([A-Za-z_$][\w$]*)/g)) res.set(m[1], { file, name: m[1] });
  for (const m of src.matchAll(/export\s+\{([^}]*)\}\s*;/g)) for (let part of m[1].split(",")) {
    part = part.trim().replace(/^type\s+/, ""); if (!part) continue;
    const [orig, alias] = part.split(/\s+as\s+/).map((s) => s.trim()); res.set(alias ?? orig, { file, name: orig });
  }
  return res;
}

const pkgs = ["durable", "codemode", "schema", "ai"];
const pi = parse("/tmp/go-ai/parity/pi.graphml");
const go = parse("/tmp/go-ai/parity/go.graphml");
const kinds = new Set(["function", "method", "type", "interface", "class", "variable", "constant", "field"]);
const piByFileName = new Map<string, Node>();
for (const n of pi.nodes) if (kinds.has(n.kind)) piByFileName.set(n.file.replace(/^pi-v170\//, U + "/") + "::" + n.name, n);
const piMember = new Map<string, string[]>();
for (const e of pi.edges) if (e.kind === "member_of") { if (!piMember.has(e.dst)) piMember.set(e.dst, []); piMember.get(e.dst)!.push(e.src); }
const piById = new Map(pi.nodes.map((n) => [n.id, n]));

type Pub = { pkg: string; entry: string; name: string; defFile: string; kind: string; owner?: string; node?: Node };
const pub: Pub[] = [];
const seenDef = new Set<string>();
for (const pkg of pkgs) for (const entry of entryFiles(pkg)) {
  for (const [name, def] of exportsOf(entry)) {
    const node = piByFileName.get(def.file + "::" + def.name);
    const key = pkg + "|" + def.file + "|" + def.name;
    if (seenDef.has(key)) continue; seenDef.add(key);
    pub.push({ pkg, entry: entry.replace(U + "/", ""), name, defFile: def.file.replace(U + "/", ""), kind: node?.kind ?? (def.file.startsWith("external:") ? "external" : "unresolved"), node });
    if (node && (node.kind === "class" || node.kind === "interface" || node.kind === "type")) for (const mid of piMember.get(node.id) ?? []) {
      const m = piById.get(mid)!;
      if (!m || (m.kind !== "method" && m.kind !== "field") || m.meta.visibility === "private" || /^[#_]/.test(m.name) || m.name === "constructor") continue;
      pub.push({ pkg, entry: entry.replace(U + "/", ""), name: m.name, owner: name, defFile: def.file.replace(U + "/", ""), kind: m.kind, node: m });
    }
  }
}

// ---- 2. Go index ----
const isTest = (f: string) => f.endsWith("_test.go");
const goNodes = go.nodes.filter((n) => n.lang === "go" && kinds.has(n.kind) && !isTest(n.file));
const goById = new Map(go.nodes.map((n) => [n.id, n]));
const goMember = new Map<string, string>(); for (const e of go.edges) if (e.kind === "member_of") goMember.set(e.src, e.dst);
const tested = new Set<string>();
for (const e of go.edges) { const s = goById.get(e.src); if (s && isTest(s.file) && ["calls", "references", "instantiates"].includes(e.kind)) tested.add(e.dst); }
const aliases: [RegExp, string][] = [[/docs?(?=family|token|$|s$)/, "document"], [/^doc$/, "document"], [/err(or)?$/, "error"], [/opts$/, "options"], [/^id$/, "id"]];
const norm = (s: string) => { let x = s.replace(/[_$-]/g, "").toLowerCase(); for (const [re, r] of aliases) x = x.replace(re, r); return x; };
const goIndex = new Map<string, Node[]>();
for (const n of goNodes) { const k = norm(n.name); (goIndex.get(k) ?? goIndex.set(k, []).get(k)!).push(n); }
const scope: Record<string, RegExp> = {
  durable: /^go-ai\/(durable|internal\/quickjs)\//, codemode: /^go-ai\/(durable|internal\/quickjs)\//,
  schema: /^go-ai\/[^/]+\.go$/, ai: /^go-ai\/([^/]+\.go$|inference\/|oauth\/|images\/|transports\/|internal\/)/,
};
const recvOf = (n: Node) => String(n.meta.receiver_type ?? n.meta.receiver ?? goById.get(goMember.get(n.id) ?? "")?.name ?? "").replace(/^\*/, "");
const docs = (() => { try { return readFileSync("/tmp/go-ai/parity/docs-corpus.txt", "utf8"); } catch { return ""; } })();

const rows = pub.map((p) => {
  const variants = new Set([norm(p.name)]);
  const base = norm(p.name).replace(/^(create|make|new|build)/, "");
  if (base !== norm(p.name)) { variants.add("new" + base); variants.add(base); }
  if (/^is[a-z]/.test(norm(p.name))) variants.add(norm(p.name).slice(2));
  const cands = [...variants].flatMap((v) => goIndex.get(v) ?? []).filter((c) => scope[p.pkg].test(c.file));
  let status = "unmatched", best: Node | undefined;
  if (p.kind === "external") status = "external-reexport";
  else if (p.owner) {
    best = cands.find((c) => norm(recvOf(c)).includes(norm(p.owner!)) || norm(p.owner!).includes(norm(recvOf(c)) || "\u0000"));
    status = best ? "matched" : cands.length ? "name-elsewhere" : "unmatched";
    if (!best) best = cands[0];
  } else { best = cands.find((c) => /^[A-Z]/.test(c.name)) ?? cands[0]; if (best) status = /^[A-Z]/.test(best.name) ? "matched" : "unexported"; }
  const documented = status !== "matched" && docs.includes(p.owner ? `${p.owner}.${p.name}` : p.name);
  return { ...p, status, documented, go: best ? `${best.file.replace(/^go-ai\//, "")}:${best.line} ${recvOf(best) ? recvOf(best) + "." : ""}${best.name}` : "", tested: best ? tested.has(best.id) : false };
});

const sum: Record<string, any> = {};
for (const r of rows) {
  const s = (sum[r.pkg] ??= { total: 0, topLevel: 0, members: 0, matched: 0, tested: 0 });
  s.total++; r.owner ? s.members++ : s.topLevel++;
  s[r.status] = (s[r.status] ?? 0) + 1;
  if (r.status === "matched" && r.tested) s.tested++;
  if (r.documented) s.documentedNonMatch = (s.documentedNonMatch ?? 0) + 1;
}
writeFileSync("/tmp/go-ai/parity/public-api-parity.tsv", ["pkg\tentry\tsymbol\tkind\tstatus\tdocumented\tgo\tgoTested\tdefFile", ...rows.map((r) => [r.pkg, r.entry, (r.owner ? r.owner + "." : "") + r.name, r.kind, r.status, r.documented, r.go, r.tested, r.defFile].join("\t"))].join("\n") + "\n");
const perEntry = new Map<string, any>();
for (const r of rows) { const k = r.pkg + " " + r.entry; const v = perEntry.get(k) ?? { total: 0, matched: 0 }; v.total++; if (r.status === "matched") v.matched++; perEntry.set(k, v); }
writeFileSync("/tmp/go-ai/parity/public-api-entries.tsv", ["entry\ttotal\tmatched\tpct", ...[...perEntry].map(([k, v]) => `${k}\t${v.total}\t${v.matched}\t${Math.round((100 * v.matched) / v.total)}`)].join("\n") + "\n");
console.log(JSON.stringify(sum, null, 1));
