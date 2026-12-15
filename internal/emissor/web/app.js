// O painel conversa com o BuscaLogo deste computador (127.0.0.1). A chave nunca vem para cá:
// o site pede, o aplicativo confere e assina.
const APP = "http://127.0.0.1:9970";
const OPEN = document.body.dataset.aberto === "sim";
const $ = id => document.getElementById(id);

let me = null; // resposta do aplicativo, com os domínios
let found = ""; // nome livre na busca
let form = null; // formulário aberto: o endereço, ou "" para um novo
const alive = new Map(); // destino -> respondeu?
let note = null; // {texto, ok}

// ---------- elementos ----------
function h(tag, props = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k === "data" || k === "aria") for (const [n, x] of Object.entries(v)) e.setAttribute(`${k}-${n}`, x);
    else if (k === "for") e.htmlFor = v;
    else if (k === "class") e.className = v;
    else e[k] = v;
  }
  e.append(...kids.flat().filter(x => x !== null && x !== undefined && x !== false));
  return e;
}
const btn = (text, onclick, cls = "") => h("button", { type: "button", class: `btn ${cls}`.trim(), textContent: text, onclick });
const select = (options, value) => {
  const s = h("select", {}, options.map(([v, t]) => h("option", { value: v, textContent: t })));
  s.value = value;
  return s;
};
const named = d => { const i = d.lastIndexOf("."); return [d.slice(0, i), h("span", { class: "tld", textContent: d.slice(i) })]; };

// ---------- aplicativo ----------
async function app(path, body) {
  const o = { targetAddressSpace: "loopback", cache: "no-store" };
  if (body !== undefined) Object.assign(o, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  let r;
  try { r = await fetch(`${APP}/api/site/${path}`, o); } catch { throw { missing: true, text: "O aplicativo não respondeu. Veja se ele está aberto." }; }
  const j = await r.json().catch(() => ({}));
  if (r.status === 404 && !j.error) throw { old: true, text: "Atualize o aplicativo BuscaLogo para usar o painel." };
  if (!r.ok) throw { status: r.status, text: sentence(j.error || "Não deu certo. Tente de novo.") };
  return j;
}
const sentence = t => t.charAt(0).toUpperCase() + t.slice(1);

async function permission() {
  for (const name of ["loopback-network", "local-network-access"]) {
    try { return (await navigator.permissions.query({ name })).state; } catch { /* nome desconhecido neste navegador */ }
  }
  return "";
}
// Sem clique, só fala com o aplicativo se o navegador já permitiu: evita um pedido do nada.
async function mayAsk() {
  const p = await permission();
  return p === "granted" || (p === "" && localStorage.getItem("entrou") === "1");
}

async function load(clicked) {
  $("miss").hidden = true;
  try {
    const s = await app("estado");
    if (!s.autorizado) {
      me = null;
      localStorage.removeItem("entrou");
      if (clicked) return authorize();
    } else if (!s.painel) {
      throw { old: true };
    } else {
      me = s;
      localStorage.setItem("entrou", "1");
      probe();
    }
  } catch (e) {
    if (!clicked && me) throw e;
    me = null;
    if (clicked || e.old) await explain(e);
  }
  draw();
}

function authorize(publish) {
  if (found) sessionStorage.setItem("nome", found);
  sessionStorage.setItem("lugar", location.hash);
  location.href = `${APP}/autorizar?site=${location.hostname}${publish ? "&publicar=1" : ""}`;
}

async function explain(e) {
  const denied = e.missing && await permission() === "denied";
  $("miss-title").textContent = e.old ? "Atualize o BuscaLogo" : denied ? "O navegador bloqueou o aplicativo" : e.missing ? "Não encontramos o BuscaLogo" : "Não deu para entrar";
  $("miss-text").textContent = e.old ? "O aplicativo deste computador é de uma versão que ainda não conversa com o site."
    : denied ? `Clique no ícone ao lado do endereço ${location.hostname}, permita o acesso a aplicativos deste dispositivo e tente de novo.`
    : e.missing ? "Se ele já está instalado neste computador, abra o aplicativo e tente de novo." : e.text;
  $("direct").hidden = !found || !e.missing;
  $("direct").href = `${APP}/#registrar=${found}`;
  $("miss").hidden = false;
}

// ---------- procurar e registrar ----------
async function search(name) {
  found = "";
  $("miss").hidden = true;
  const box = $("answer");
  box.replaceChildren(h("p", { class: "muted", textContent: "Procurando…" }));
  let text, cls = "taken";
  try {
    const j = await (await fetch(`/api/dominio/${encodeURIComponent(name)}`)).json();
    if (j.erro) throw j.erro;
    const mine = me?.dominios.some(d => d.dominio === name);
    text = { livre: `${name} está livre`, registrado: mine ? `${name} já é seu` : `${name} já tem dono`, reservado: `${name} é um nome reservado`, invalido: "Use só letras sem acento, números e hífen" }[j.situacao] || "Resposta inesperada";
    if (j.situacao === "livre") { found = name; cls = "free"; }
    if (mine) { box.replaceChildren(); $("seek").reset(); location.hash = `#/${name}`; return; }
  } catch (x) {
    text = typeof x === "string" ? sentence(x) : "Não deu para consultar agora. Tente de novo.";
  }
  box.replaceChildren(h("p", { class: cls, textContent: text }));
  if (!found) return;
  if (!OPEN) box.append(h("span", { class: "muted", textContent: "O registro está fechado no momento." }));
  else box.append(btn(ready() ? `Registrar ${name}` : "Entrar para registrar", e => ready() ? register(e.currentTarget) : load(true), "primary"));
}

async function register(b) {
  const name = found;
  b.disabled = true;
  try {
    await app("registrar", { dominio: name });
    found = "";
    $("answer").replaceChildren();
    $("seek").reset();
    await load(false);
    // O próximo passo já fica aberto: dizer o que abre no domínio novo.
    go(name, { ok: true, texto: `Pronto, ${name} é seu.${canPublish() ? " Agora escolha o que abre nele." : " Ele aponta para este computador."}` }, canPublish() ? name : null);
  } catch (e) {
    b.disabled = false;
    $("answer").querySelector("p").replaceWith(h("p", { class: "taken", textContent: e.text }));
  }
}

// ---------- o que cada endereço abre ----------
const ready = () => !!me && me.cadastro_ativo;
const canPublish = () => !!me?.pode_publicar && !!me.publicar;
const byName = n => (me.sites || []).find(s => s.nome === n);
const isHere = ip => !!me.meu_endereco && ip === me.meu_endereco;
const shortOf = (d, n) => (n === d.dominio ? "" : n.slice(0, -d.dominio.length - 1));
const recordsOf = (d, n) => (n === d.dominio ? (d.enderecos || []).map(valor => ({ tipo: "AAAA", valor })) : d.registros.filter(r => r.nome === shortOf(d, n)));

// O domínio e tudo que existe abaixo dele, venha do DNS ou dos sites.
function namesOf(d) {
  const all = [...d.registros.map(r => `${r.nome}.${d.dominio}`), ...(me.sites || []).map(s => s.nome).filter(n => n.endsWith(`.${d.dominio}`))];
  return [d.dominio, ...[...new Set(all)].sort()];
}
function reachesHere(d, n, seen = []) {
  if (seen.includes(n)) return false;
  return recordsOf(d, n).some(r => (r.tipo === "AAAA" ? isHere(r.valor) : namesOf(d).includes(r.valor) && reachesHere(d, r.valor, [...seen, n])));
}
const portOf = u => u.port || (u.protocol === "https:" ? "443" : "80");
function program(dest) {
  const u = new URL(dest), path = u.pathname === "/" ? "" : `, em ${u.pathname}`;
  return u.hostname === "127.0.0.1" ? `o programa da porta ${portOf(u)} deste computador${path}` : `o aparelho ${u.hostname}, porta ${portOf(u)}${path}`;
}

// look resume um endereço: {kind, text, site}. kind: nada, programa, pasta, igual, rede.
function look(d, n) {
  const recs = recordsOf(d, n), site = byName(n), alias = recs.find(r => r.tipo === "ALIAS");
  if (alias && (!site || namesOf(d).includes(alias.valor))) return { kind: "igual", site, alias: alias.valor, text: `Abre o mesmo que ${alias.valor}` };
  if (site?.tipo === "proxy") return { kind: "programa", site, text: `Abre ${program(site.destino)}` };
  if (site) return { kind: "pasta", site, text: "Abre uma pasta publicada pelo aplicativo" };
  if (recs.length && !recs.some(r => isHere(r.valor))) return { kind: "rede", text: `Vai para o computador ${recs[0].valor}` };
  if (!canPublish()) return { kind: "nada", text: recs.length ? "Vai para este computador" : "Ainda não vai para lugar nenhum" };
  return { kind: "nada", text: "Nada escolhido ainda" };
}

function stateOf(d, n) {
  const l = look(d, n), s = l.site, t = (cls, text, small) => [h("span", { class: cls, textContent: text }), small && h("small", { textContent: small })];
  if (!s) return l.kind === "nada" ? t("off", canPublish() ? "Sem uso" : "") : t("off", "Em outro lugar da rede");
  if (!s.ligado) return t("off", "Desligado");
  if (!reachesHere(d, n)) return t("warn", "Não chega aqui", "O endereço aponta para outro computador. Use Mudar e salve de novo.");
  if (s.tipo === "proxy") {
    if (!alive.has(s.destino)) return t("off", "Conferindo…");
    if (!alive.get(s.destino)) return t("warn", "Fora do ar", "O programa não respondeu. Veja se ele está aberto.");
  }
  return s.certificado ? t("on", "No ar") : t("on", "No ar, com aviso", "Falta o certificado, e o navegador vai avisar.");
}
function paintStates() {
  for (const e of document.querySelectorAll("[data-host]")) {
    const d = me?.dominios.find(x => e.dataset.host === x.dominio || e.dataset.host.endsWith(`.${x.dominio}`));
    if (d) e.replaceChildren(...stateOf(d, e.dataset.host).filter(Boolean));
  }
}
async function probe() {
  if (!canPublish()) return;
  const todo = new Map((me.sites || []).filter(s => s.tipo === "proxy" && s.ligado).map(s => [s.destino, s.nome]));
  await Promise.all([...todo].map(async ([destino, nome]) => {
    try { alive.set(destino, (await app("proxy/testar", { nome, destino })).responde); } catch { alive.set(destino, false); }
    paintStates();
  }));
}

// ---------- telas ----------
const current = () => me?.dominios.find(d => d.dominio === location.hash.split("/")[1]);
function go(name, message, open = null) {
  note = message || null;
  form = open;
  keep = true;
  if (location.hash === `#/${name}`) { keep = false; draw(); } else location.hash = `#/${name}`;
}
let keep = false;

function draw() {
  const on = ready(), d = on && current();
  document.body.classList.toggle("signed", on);
  $("in").hidden = on || !OPEN;
  $("out").hidden = !me;
  $("how").hidden = on;
  $("find").hidden = !!d;
  $("panel").hidden = !on;
  if (me && !on) explain({ text: "Entre na sua conta no BuscaLogo Agent e tente de novo." });
  if (!on) return;
  $("panel").replaceChildren(...(d ? drawDomain(d) : drawList()).filter(Boolean));
  paintStates();
}

function permit() {
  if (canPublish()) return null;
  if (!me.pode_publicar) {
    return h("div", { class: "help" }, h("h3", { textContent: "Quer abrir programas seus nos domínios?" }),
      h("p", { textContent: "O BuscaLogo DNS cuida dos endereços. Para publicar programas deste computador, instale o BuscaLogo Agent." }),
      h("div", { class: "row" }, h("a", { class: "btn", href: "https://buscalogo.com/baixar", textContent: "Conhecer o Agent" })));
  }
  return h("div", { class: "help" }, h("h3", { textContent: "Falta uma permissão" }),
    h("p", { textContent: "Para ver e escolher o que abre em cada domínio, o aplicativo precisa da sua autorização. É só uma vez." }),
    h("div", { class: "row" }, btn("Permitir no aplicativo", () => authorize(true), "primary")));
}

const status = host => h("div", { class: "state", data: { host } });
let filter = "";
function drawList() {
  const all = [...me.dominios].sort((a, b) => a.dominio.localeCompare(b.dominio));
  if (!all.length) {
    return [h("div", { class: "empty" }, h("h1", { textContent: "Você ainda não tem domínios" }), h("p", { textContent: "Procure um nome acima. Se estiver livre, ele é seu em um clique." }))];
  }
  const box = h("div");
  const fill = () => {
    const show = all.filter(d => d.dominio.includes(filter.trim().toLowerCase()));
    const used = show.filter(d => namesOf(d).some(n => look(d, n).kind !== "nada")), idle = show.filter(d => !used.includes(d));
    const line = d => {
      const l = look(d, d.dominio), extra = namesOf(d).length - 1;
      return h("li", {}, h("div", { class: "line" },
        h("div", {}, h("strong", {}, named(d.dominio)), h("div", { class: "what", textContent: l.text + (extra ? `, e mais ${extra} ${extra > 1 ? "endereços" : "endereço"}` : "") })),
        status(d.dominio),
        h("div", { class: "acts" }, l.site?.ligado && h("a", { class: "btn quiet", href: `https://${d.dominio}/`, target: "_blank", rel: "noopener", textContent: "Abrir", ariaLabel: `Abrir ${d.dominio}` }),
          h("a", { class: "btn", href: `#/${d.dominio}`, textContent: l.kind === "nada" && canPublish() ? "Escolher o que abre" : "Configurar", ariaLabel: `Configurar ${d.dominio}` }))));
    };
    box.replaceChildren(...[
      used.length && h("h2", { class: "group", textContent: `Em uso (${used.length})` }), used.length && h("ul", { class: "rows" }, used.map(line)),
      idle.length && h("h2", { class: "group", textContent: canPublish() ? `Sem nada escolhido (${idle.length})` : `Domínios (${idle.length})` }), idle.length && h("ul", { class: "rows" }, idle.map(line)),
      !show.length && h("p", { class: "empty muted", textContent: "Nenhum domínio seu tem esse nome." }),
    ].filter(Boolean));
    paintStates();
  };
  const search = h("input", { type: "search", value: filter, placeholder: "Filtrar", autocomplete: "off", ariaLabel: "Filtrar meus domínios", oninput: () => { filter = search.value; fill(); } });
  fill();
  return [h("div", { class: "head" }, h("h1", { textContent: "Meus domínios" }), all.length > 8 && search), permit(), box];
}

const day = ms => (ms ? new Date(ms).toLocaleString("pt-BR", { dateStyle: "long", timeStyle: "short" }) : "Sem data");
function drawDomain(d) {
  const list = namesOf(d), full = me.aplicativo !== "dns";
  const rows = h("ul", { class: "rows" }, list.map(n => {
    const l = look(d, n), s = l.site, link = s?.ligado || l.kind === "rede" || l.kind === "igual";
    return h("li", {}, h("div", { class: "line" },
      h("div", {}, h("strong", {}, link ? h("a", { href: `https://${n}/`, target: "_blank", rel: "noopener", textContent: n }) : n), h("div", { class: "what", textContent: l.text })),
      status(n),
      h("div", { class: "acts" },
        s?.editavel && btn(s.ligado ? "Desligar" : "Ligar", e => act(e.currentTarget, () => app("proxy", { nome: n, destino: s.destino, ligado: !s.ligado }), s.ligado ? `${n} foi desligado.` : `${n} está ligado.`), "quiet"),
        s && !s.editavel ? h("a", { class: "btn", href: `${APP}/`, textContent: "Mudar no aplicativo" }) : form !== n && btn(l.kind === "nada" && canPublish() ? "Escolher o que abre" : "Mudar", () => openForm(n)))),
      form === n && editor(d, n));
  }));
  return [
    h("a", { class: "back", href: "#/", textContent: "Voltar para meus domínios" }),
    h("h1", { class: "title" }, named(d.dominio)),
    h("p", { class: "sub", textContent: "Escolha o que aparece quando alguém digita cada endereço." }),
    h("p", { class: `msg ${note?.ok ? "ok" : "bad"}`, id: "msg", role: "status", textContent: note?.texto || "" }),
    permit(), rows,
    form === "" ? editor(d, "") : h("div", { class: "row" }, btn(`Criar outro endereço em ${d.dominio}`, () => openForm(""))),
    h("details", {}, h("summary", { textContent: "Detalhes, transferência e cópia de segurança" }),
      h("dl", { class: "facts" },
        h("dt", { textContent: "Registrado em" }), h("dd", { textContent: day(d.registrado_em) }),
        h("dt", { textContent: "Última mudança" }), h("dd", { textContent: day(d.alterado_em) }),
        h("dt", { textContent: "Endereço na rede" }), h("dd", { textContent: (d.enderecos || []).map(ip => (isHere(ip) ? `${ip} (este computador)` : ip)).join(", ") || "Nenhum" }),
        h("dt", { textContent: "Chave do dono" }), h("dd", { textContent: me.chave })),
      h("p", { textContent: "Transferir o domínio e guardar a cópia de segurança ficam só no aplicativo, porque quem tem a cópia pode tomar seus domínios." }),
      h("div", { class: "row" }, h("a", { class: "btn", href: `${APP}/${full ? "" : "#dominios"}`, textContent: "Abrir o aplicativo" }))),
  ];
}

function openForm(n) {
  form = n;
  note = null;
  draw();
  const f = $("panel").querySelector(".form");
  f?.querySelector("input:checked, input")?.focus({ preventScroll: true });
  f?.scrollIntoView({ block: "nearest" });
}

async function act(button, fn, ok) {
  button.disabled = true;
  try {
    await fn();
    form = null;
    note = { ok: true, texto: ok };
    await load(false);
  } catch (e) {
    button.disabled = false;
    if (e.status === 401) { me = null; draw(); return explain(e); }
    // O que a pessoa digitou continua na tela: só a mensagem aparece.
    const m = $("panel").querySelector(".form .msg") || $("msg");
    m.className = "msg bad";
    m.textContent = e.text || "Não deu certo. Tente de novo.";
  }
}

// ---------- o que abre neste endereço? ----------
const COMMON = [3000, 3001, 4000, 4200, 5000, 5173, 8000, 8080, 8081, 8100, 8888, 9000];

function editor(d, n) {
  const fresh = n === "", apex = n === d.dominio, l = fresh ? { kind: "nada" } : look(d, n), u = l.site?.destino ? new URL(l.site.destino) : null;
  const local = !u || (u.hostname === "127.0.0.1" && u.protocol === "http:" && u.pathname === "/");
  const twins = namesOf(d).filter(x => x !== n && !["pasta", "nada", "igual"].includes(look(d, x).kind));
  let pick = l.kind === "programa" ? (local ? "pc" : "lan") : l.kind === "igual" ? "igual" : l.kind === "rede" ? "rede" : canPublish() ? "pc" : "rede";
  if (pick === "igual" && !twins.includes(l.alias)) pick = "rede";

  const name = h("input", { id: "f-nome", placeholder: "loja", autocomplete: "off", spellcheck: false, autocapitalize: "none" });
  const text = (id, value, placeholder, extra = {}) => h("input", { id, value, placeholder, autocomplete: "off", spellcheck: false, autocapitalize: "none", ...extra });
  const port = text("f-porta", local && u ? portOf(u) : "", "3000", { inputMode: "numeric" });
  const lan = text("f-lan", local ? "" : l.site.destino.replace(/^http:\/\//, ""), "192.168.0.10:3000");
  const net = text("f-rede", l.kind === "rede" ? recordsOf(d, n)[0].valor : l.alias || "", apex ? "200:…" : "200:… ou musica.bl");
  const twin = select(twins.map(x => [x, x]), twins.includes(l.alias) ? l.alias : twins[0]);
  twin.id = "f-igual";
  const found = h("div", { class: "found" });
  const msg = h("p", { class: "msg", role: "alert" });
  const say = (t, ok) => { msg.className = `msg ${ok ? "ok" : "bad"}`; msg.textContent = t; };
  let sure = ""; // destino que não respondeu, mas a pessoa quer salvar mesmo assim

  const opts = [
    canPublish() && ["pc", "Um programa deste computador", "Um site ou sistema que já roda aqui.", [h("label", { for: "f-porta", textContent: "Porta do programa" }), port, h("p", { class: "hint", textContent: "É o número no fim do endereço do programa. Em localhost:3000, é 3000." }), found]],
    canPublish() && ["lan", "Um aparelho da minha rede local", "Outro computador, câmera ou servidor da casa ou da empresa.", [h("label", { for: "f-lan", textContent: "Endereço e porta do aparelho" }), lan]],
    !apex && twins.length && ["igual", "O mesmo que outro endereço", `Por exemplo, www.${d.dominio} abrir o mesmo que ${d.dominio}.`, [h("label", { for: "f-igual", textContent: "Abrir o mesmo que" }), twin]],
    ["rede", "Outro computador da rede BuscaLogo", "Quando o site está publicado em outro computador.", [h("label", { for: "f-rede", textContent: apex ? "Endereço do computador" : "Endereço ou nome do computador" }), net, h("p", { class: "hint", textContent: "Aparece no painel do BuscaLogo daquele computador e começa com 2 ou 3." })]],
    apex && l.kind !== "nada" && ["nada", "Nada por enquanto", "O domínio continua seu, só não abre nada.", []],
  ].filter(Boolean);
  const group = h("fieldset", {}, h("legend", { textContent: fresh ? "O que abre nele?" : "Escolha uma opção" }));
  const extras = {};
  for (const [k, title, small, more] of opts) {
    const radio = h("input", { type: "radio", name: "abre", value: k, checked: k === pick, onchange: () => { pick = k; sync(); } });
    extras[k] = h("div", { class: "more" }, more);
    group.append(h("label", { class: "choice" }, radio, h("span", {}, title, h("small", { textContent: small }))), extras[k]);
  }

  async function scan() {
    if (found.dataset.feito) return;
    found.dataset.feito = "1";
    const up = [];
    await Promise.all(COMMON.map(async p => { try { if ((await app("proxy/testar", { nome: d.dominio, destino: String(p) })).responde) up.push(p); } catch { /* porta do próprio BuscaLogo */ } }));
    if (up.length) found.replaceChildren("Respondendo agora:", ...up.sort((a, b) => a - b).map(p => btn(String(p), () => { port.value = p; say(""); })));
  }
  function sync() {
    for (const k in extras) extras[k].hidden = k !== pick || !extras[k].childNodes.length;
    say("");
    save.textContent = "Salvar";
    sure = "";
    if (pick === "pc") scan();
  }

  const save = h("button", { type: "submit", class: "btn primary", textContent: "Salvar" });
  const f = h("form", { class: "form", noValidate: true },
    h("h3", { textContent: fresh ? "Novo endereço" : `O que abre em ${n}?` }),
    fresh && h("div", { class: "row" }, h("label", { for: "f-nome", textContent: "Nome" }), h("div", { class: "name" }, name, h("span", { textContent: `.${d.dominio}` }))),
    group, msg,
    h("div", { class: "row" }, save, btn("Cancelar", () => { form = null; draw(); }, "quiet"),
      !fresh && !apex && btn("Excluir endereço", e => act(e.currentTarget, () => apply(d, n, { remove: true }), `${n} foi excluído.`), "quiet")));

  f.onsubmit = async e => {
    e.preventDefault();
    for (const c of [name, port, lan, net]) c.removeAttribute("aria-invalid");
    const fail = (c, t) => { c.setAttribute("aria-invalid", "true"); say(t); c.focus(); };
    let host = n;
    if (fresh) {
      const s = name.value.trim().toLowerCase().replace(new RegExp(`\\.?${d.dominio.replace(".", "\\.")}$`), "");
      if (!/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.){0,2}[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(s)) return fail(name, "Escreva um nome com letras sem acento, números ou hífen, como loja.");
      host = `${s}.${d.dominio}`;
      if (namesOf(d).includes(host)) return fail(name, `${host} já existe. Use Mudar na linha dele.`);
    }
    const plan = {};
    if (pick === "pc" || pick === "lan") {
      const c = pick === "pc" ? port : lan, v = c.value.trim();
      if (pick === "pc" && !/^\d{1,5}$/.test(v)) return fail(c, "Escreva a porta do programa, só com números, como 3000.");
      if (!v) return fail(c, "Escreva o endereço e a porta do aparelho, como 192.168.0.10:3000.");
      if (!me.meu_endereco) return say("Este computador ainda não entrou na rede BuscaLogo. Espere um pouco e tente de novo.");
      plan.dest = v;
      if (sure !== v) {
        save.disabled = true;
        say("Conferindo se o programa responde…", true);
        let up;
        try { up = (await app("proxy/testar", { nome: host, destino: v })).responde; } catch (x) { save.disabled = false; return fail(c, x.text); }
        save.disabled = false;
        if (!up) {
          sure = v;
          save.textContent = "Salvar assim mesmo";
          return fail(c, "Nada respondeu aí. Veja se o programa está aberto e se o número está certo.");
        }
      }
    } else if (pick === "igual") plan.twin = twin.value;
    else if (pick === "rede") {
      const v = net.value.trim().toLowerCase();
      if (/^[23][0-9a-f]{2}:[0-9a-f:]+$/.test(v)) plan.addr = v;
      else if (!apex && /^([a-z0-9-]+\.)+(bl|lo)$/.test(v) && v !== host) plan.alias = v;
      else return fail(net, apex ? "Escreva o endereço do computador na rede BuscaLogo. Ele começa com 2 ou 3." : "Escreva o endereço do computador, que começa com 2 ou 3, ou um nome como musica.bl.");
    } else plan.off = true;
    act(save, () => apply(d, host, plan), plan.off ? `${host} não abre mais nada.` : `Pronto. ${host} foi salvo.`);
  };
  port.oninput = lan.oninput = () => { if (sure) { sure = ""; save.textContent = "Salvar"; say(""); } };
  sync();
  return f;
}

// apply traduz a escolha em DNS e proxy, e só grava o que mudou.
async function apply(d, n, plan) {
  const apex = n === d.dominio, site = byName(n);
  let records;
  let dest = plan.dest;
  if (plan.twin) {
    const t = look(d, plan.twin);
    records = [{ tipo: "ALIAS", valor: plan.twin }];
    // Quem atende precisa conhecer os dois nomes, então o programa é ligado também neste.
    if (t.site?.tipo === "proxy") dest = t.site.destino;
  } else if (plan.alias) records = [{ tipo: "ALIAS", valor: plan.alias }];
  else if (plan.addr) records = [{ tipo: "AAAA", valor: plan.addr }];
  else if (plan.dest && !recordsOf(d, n).some(r => r.tipo === "AAAA" && isHere(r.valor))) records = [{ tipo: "AAAA", valor: me.meu_endereco }];
  else if (plan.remove) records = [];

  if (dest) await app("proxy", { nome: n, destino: dest, ligado: true });
  else if (site?.editavel) await app("proxy/remover", { nome: n });
  // Endereços que abrem "o mesmo que este" acompanham a mudança.
  if (canPublish()) {
    for (const r of d.registros.filter(r => r.tipo === "ALIAS" && r.valor === n)) {
      const follower = `${r.nome}.${d.dominio}`, fs = byName(follower);
      if (plan.dest) await app("proxy", { nome: follower, destino: plan.dest, ligado: fs ? fs.ligado : true });
      else if (fs?.editavel) await app("proxy/remover", { nome: follower });
    }
  }
  if (!records) return;
  const short = shortOf(d, n);
  const body = { dominio: d.dominio, versao: d.versao, enderecos: d.enderecos || [], registros: d.registros };
  if (apex) body.enderecos = records.map(r => r.valor);
  else body.registros = [...d.registros.filter(r => r.nome !== short), ...records.map(r => ({ nome: short, ...r }))];
  await app("dns", body);
}

// ---------- início ----------
$("seek").onsubmit = e => {
  e.preventDefault();
  search($("n").value.trim().toLowerCase().replace(/\.(bl|lo)$/, "") + $("t").value);
};
$("in").onclick = $("again").onclick = () => load(true);
$("out").onclick = async () => {
  try { await app("sair", {}); } catch { /* sair vale mesmo com o aplicativo fechado */ }
  localStorage.removeItem("entrou");
  me = form = note = null;
  $("answer").replaceChildren();
  history.replaceState(null, "", "/");
  draw();
};
window.addEventListener("hashchange", () => {
  if (!keep) form = note = null;
  keep = false;
  draw();
  scrollTo(0, 0);
});
// Voltar a esta aba mostra o que mudou no aplicativo, sem atropelar um formulário aberto.
document.addEventListener("visibilitychange", () => { if (!document.hidden && me && form === null) load(false).catch(() => {}); });

(async () => {
  const back = location.hash === "#entrou";
  if (back) history.replaceState(null, "", `/${sessionStorage.getItem("lugar") || ""}`);
  const name = sessionStorage.getItem("nome");
  sessionStorage.removeItem("nome");
  sessionStorage.removeItem("lugar");
  if (OPEN && (back || await mayAsk())) {
    document.body.classList.add("signed");
    $("how").hidden = true;
    $("panel").hidden = false;
    $("panel").replaceChildren(h("div", { class: "bone big" }), h("div", { class: "bone" }), h("div", { class: "bone" }), h("div", { class: "bone" }));
    await load(false);
  }
  draw();
  if (name) {
    const i = name.lastIndexOf(".");
    $("n").value = name.slice(0, i);
    $("t").value = name.slice(i);
    search(name);
  }
})();
