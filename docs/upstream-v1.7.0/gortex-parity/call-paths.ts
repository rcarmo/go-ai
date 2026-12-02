import { readFileSync } from "node:fs";

type Symbol = { id: string; path: string; line: string; name: string };
type Edge = { to: string; line: string };
type Graph = { symbols: Map<string, Symbol>; calls: Map<string, Edge[]> };
const xmlText = (s: string) => s.replace(/&(?:amp|lt|gt|quot|apos);|&#\d+;/g, value => {
  const escapes: Record<string, string> = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&apos;": "'" };
  return escapes[value] ?? String.fromCodePoint(Number(value.slice(2, -1)));
});
function graph(filename: string, prefix: string): Graph {
  const text = readFileSync(filename, "utf8");
  const symbols = new Map<string, Symbol>();
  const calls = new Map<string, Edge[]>();
  const nodeRe = /<node id="([^"]+)">([\s\S]*?)<\/node>/g;
  const data = (body: string, key: string) => xmlText(new RegExp(`<data key="${key}">([^<]+)<\\/data>`).exec(body)?.[1] ?? "");
  for (const [, idXML, body] of text.matchAll(nodeRe)) {
    const id = xmlText(idXML);
    const path = data(body, "file_path");
    const language = data(body, "language");
    if (!id.startsWith(prefix + "/") || path.endsWith("_test.go") || path.includes("/test/") || !["go", "typescript"].includes(language)) continue;
    if (!["function", "method", "interface", "class", "type", "field"].includes(data(body, "kind"))) continue;
    symbols.set(id, { id, path: path.slice(prefix.length + 1), line: data(body, "start_line"), name: id.split("::").at(-1)! });
  }
  for (const m of text.matchAll(/<edge\s+([^>]+)>([\s\S]*?)<\/edge>/g)) {
    if (data(m[2], "edge_kind") !== "calls") continue;
    const from = xmlText(/\bsource="([^"]+)"/.exec(m[1])?.[1] ?? "");
    const to = xmlText(/\btarget="([^"]+)"/.exec(m[1])?.[1] ?? "");
    if (!symbols.has(from) || !symbols.has(to)) continue;
    const edge = { to, line: data(m[2], "edge_line") };
    const out = calls.get(from) ?? [];
    out.push(edge);
    calls.set(from, out);
  }
  return { symbols, calls };
}
function resolve(graph: Graph, selector: string): string {
  if (!selector) return "";
  const matches = [...graph.symbols.keys()].filter(k => k.endsWith("/" + selector));
  if (matches.length !== 1) throw new Error(`expected one node for ${selector}; got ${matches.join(", ") || "none"}`);
  return matches[0];
}
function path(graph: Graph, start: string, goal: string): string {
  const seen = new Set([start]);
  const queue = [{ id: start, steps: [] as Edge[] }];
  for (let i = 0; i < queue.length; i++) {
    const { id, steps } = queue[i];
    if (id === goal) {
      const format = (id: string) => { const s = graph.symbols.get(id)!; return `${s.name} (${s.path}:${s.line})`; };
      return [format(start), ...steps.map(e => `-[${e.line || "?"}]-> ${format(e.to)}`)].join(" ");
    }
    if (steps.length === 5) continue;
    for (const edge of graph.calls.get(id) ?? []) if (!seen.has(edge.to)) {
      seen.add(edge.to);
      queue.push({ id: edge.to, steps: [...steps, edge] });
    }
  }
  return "not resolved within 5 calls";
}
const [piExport, goExport, probesFile] = process.argv.slice(2);
if (!piExport || !goExport || !probesFile) throw new Error("usage: bun call-paths.ts pi.graphml go.graphml paths.json");
const pi = graph(piExport, "pi-v170"), go = graph(goExport, "go-ai");
const checks = JSON.parse(readFileSync(probesFile, "utf8")) as [string, string, string, string, string][];
console.log("probe\tupstream_from\tupstream_to\tupstream_calls\tgo_from\tgo_to\tgo_calls");
for (const [label, p1, p2, g1, g2] of checks) {
  const probe = (g: Graph, from: string, to: string) => {
    try { return path(g, resolve(g, from), resolve(g, to)); }
    catch (e) { return String(e); }
  };
  console.log([label, p1, p2, probe(pi, p1, p2), g1, g2, probe(go, g1, g2)].join("\t"));
}
