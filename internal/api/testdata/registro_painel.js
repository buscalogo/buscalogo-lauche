// Clica em "Abrir o registro.bl" (frontend/app.js) no navegador e dentro das janelas Neutralino.
// Uso: node registro_painel.js caminho/do/app.js caminho/do/main.js
const assert = require("assert");
const fs = require("fs");
const src = fs.readFileSync(process.argv[2], "utf8");
const a = src.indexOf("let shellOpensRegistry"), b = src.indexOf("function initDomains(", a);
assert(a > 0 && b > a, "o app.js mudou de forma: ajuste os recortes");
const casca = fs.readFileSync(process.argv[3], "utf8");
for (const m of ["buscalogo-opens-registry?", "buscalogo-opens-registry", "buscalogo-open-registry"])
  assert(casca.includes(`"${m}"`), `a janela não conhece ${m}`);

// fora: null no navegador; senão, se a página de fora conhece o pedido. Devolve quem abriu.
async function clica(fora, sistema, agente = true) {
  const abriu = [];
  let ouvinte, clique;
  const window = { addEventListener: (_, f) => (ouvinte = f) };
  window.parent = fora === null ? window : {
    postMessage({ type }) {
      if (!fora) return;
      if (type === "buscalogo-opens-registry?") ouvinte({ source: window.parent, data: { type: "buscalogo-opens-registry" } });
      if (type === "buscalogo-open-registry") abriu.push("janela");
    },
  };
  const link = { href: "https://registro.bl/", addEventListener: (_, f) => (clique = f) };
  new Function("window", "document", "navigator", "openExternal", "toast", src.slice(a, b))(
    window, { querySelectorAll: () => [link] }, { userAgent: sistema },
    async (u) => (abriu.push(`agente ${u}`), agente), (t) => abriu.push(t));
  let padrao = true;
  await clique({ preventDefault: () => (padrao = false) });
  if (padrao) abriu.push("link");
  return abriu.join("; ");
}

(async () => {
  const linux = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15", windows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64)";
  assert.equal(await clica(null, linux), "link");
  assert.equal(await clica(true, linux), "janela");
  assert.equal(await clica(true, windows), "janela");
  assert.equal(await clica(false, linux), "agente https://registro.bl/");
  assert.equal(await clica(false, windows), "link");
  assert.match(await clica(false, linux, false), /Abra https:\/\/registro\.bl\/ no navegador/);
})().catch((e) => { console.error(e); process.exit(1); });
