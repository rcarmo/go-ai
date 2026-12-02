import { readFileSync, writeFileSync } from "fs";
const rows = readFileSync("public-api-parity.tsv","utf8").trim().split("\n").slice(1).map(l=>l.split("\t"));
const t: Record<string, Record<string, Record<string, number>>> = {};
for (const [pkg,entry,sym,kind,status,documented] of rows) {
  const k = sym.includes(".") ? "member" : (kind==="function"?"function":kind==="variable"||kind==="constant"?"value":kind==="class"?"class":kind==="external"?"external":"type");
  const st = status==="matched"?"matched":status==="external-reexport"?"external":"gap";
  ((t[pkg] ??= {})[k] ??= {matched:0,gap:0,external:0,documented:0})[st]++;
  if (st==="gap" && documented==="true") t[pkg][k].documented++;
}
let out = "| Package | Kind | Upstream | Name-matched | Gap | Gap mentioned in docs |\n|---|---|---:|---:|---:|---:|\n";
for (const [pkg,ks] of Object.entries(t)) for (const [k,v] of Object.entries(ks)) if (k!=="external") out += `| ${pkg} | ${k} | ${v.matched+v.gap} | ${v.matched} | ${v.gap} | ${v.documented} |\n`;
console.log(out);
const fn = rows.filter(r=>r[4]!=="matched" && r[4]!=="external-reexport" && !r[2].includes(".") && (r[3]==="function"||r[3]==="variable"||r[3]==="class"));
writeFileSync("gap-functions-values.tsv", fn.map(r=>[r[0],r[1],r[2],r[3],r[5]].join("\t")).join("\n")+"\n");
console.log("behavioral gaps (functions/values/classes):", fn.length);
