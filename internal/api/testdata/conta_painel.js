// Roda as funções de conta do painel (frontend/app.js) numa página e num Agent simulados.
// Uso: node conta_painel.js caminho/do/app.js
const assert = require("assert");
const src = require("fs").readFileSync(process.argv[2], "utf8");
const a = src.indexOf("function setSetupGate("), b = src.indexOf("// Perfil só-DNS", a);
const c = src.indexOf("function accountIsKnown("), d = src.indexOf("function saveTextViaShell(");
assert(a > 0 && b > a && c > b && d > c, "o app.js mudou de forma: ajuste os recortes");

function pagina(agente) {
  const els = {};
  const caixa = {}; // o <details> em volta de cada campo
  const $ = (s) => els[s] ??= {
    value: "", textContent: "", style: { display: "none" }, setAttribute() {}, classList: { toggle() {} },
    closest: () => (caixa[s] ??= { open: false }),
  };
  const p = { $, avisos: [], pedidos: [], aceita: true, mensagens: [], esperas: 0 };
  const window = { confirm: (t) => (p.avisos.push(t.split("\n")[0]), p.aceita) };
  const fetch = async (url, o) => {
    const corpo = o?.body ? JSON.parse(o.body) : null;
    if (corpo) p.pedidos.push(corpo);
    const [status, json] = agente(url.replace("/api/account/", ""), corpo); // um erro aqui é falha de rede
    return { ok: status < 300, status, json: async () => (typeof json === "string" ? JSON.parse(json) : json) };
  };
  const msg = (t) => p.mensagens.push(t);
  const document = { body: { classList: { toggle() {} } }, querySelector: () => null };
  const espera = (f) => (p.esperas++, setTimeout(f, 1)); // o relógio do painel, sem a demora
  const nomes = "applyAccountMe, refreshAccountInfo, bootAccountGate, gateNewAccount, gateLogin, gateImport, setupRegister";
  Object.assign(p, new Function("$", "window", "fetch", "document", "toast", "showAccountMsg", "showSetupMsg", "showGateLoginMsg", "applyDNSProfile", "setTimeout",
    `let dnsProfileApplied = false;\n${src.slice(a, b)}\n${src.slice(c, d)}\nreturn { ${nomes} };`)(
    $, window, fetch, document, () => {}, msg, msg, msg, () => {}, espera));
  p.saida = () => $("#gate-lost-key").style.display !== "none";
  p.entrada = () => $("#setup-panel-login").style.display !== "none";
  p.tela = () => ["register", "login", "wait"].filter((n) => $(`#setup-panel-${n}`).style.display !== "none").join() || ($("#setup-gate").style.display === "none" ? "painel" : "nada");
  p.convida = () => p.tela() === "register" && $("#setup-title").textContent === "Crie sua conta";
  p.formNova = () => $("#gate-new-username").closest("details");
  return p;
}

// Agente com o estado da conta: chave é "ok", "ausente"…; cadastro diz se há conta.
function agente(e) {
  const me = () => ({
    has_account: e.cadastro, logged_in: !!e.dentro, setup_required: !e.cadastro && !e.chave, user: e.dentro ? { username: "ana" } : undefined,
    ...(e.dentro ? { chave: "ok" } : e.chave ? { chave: e.chave } : {}),
  });
  return (rota, corpo) => {
    if (rota === "me") return [200, me()];

    if (rota === "import") { Object.assign(e, { chave: "ok", cadastro: true, dentro: true }); return [200, { me: me() }]; }
    if (rota === "login") {
      if (e.chave !== "ok") return [409, { error: "sem chave", chave_ausente: true, chave_danificada: e.chave === "danificada" }];
      e.dentro = true; return [200, { me: me() }];
    }
    if (!corpo.substituir_conta && e.chave) return [409, { error: "já tem conta", conta_existente: true }];
    if (corpo.chave_perdida && e.chave === "ok") return [409, { error: "a chave está funcionando", conta_existente: true, chave: "ok" }];
    Object.assign(e, { chave: "ok", cadastro: true, dentro: true, trocas: (e.trocas || 0) + 1 });
    return [200, { me: me() }];
  };
}

const preenche = (p) => { for (const c of ["username", "password", "password-confirm"]) p.$(`#gate-new-${c}`).value = "secret12"; };

(async () => {
  for (const situacao of ["ausente", "danificada", "outra"]) {
    for (const volta of ["gateImport", "gateNewAccount"]) {
      const e = { chave: situacao, cadastro: true };
      const p = pagina(agente(e));
      await p.refreshAccountInfo();
      assert(p.entrada() && p.saida(), `${situacao}: a saída não apareceu`);
      // Consultar de novo não reabre o que a pessoa fechou, nem apaga o que ela escreveu.
      p.$("#gate-import-file").closest().open = false; p.formNova().open = true; preenche(p);
      await p.refreshAccountInfo();
      assert(!p.$("#gate-import-file").closest().open && p.formNova().open && p.$("#gate-new-password").value, "a consulta mexeu no formulário");
      p.$("#gate-import-file").files = [{ text: async () => "{}" }];
      await p[volta]();
      assert(e.dentro, `${situacao}/${volta}: não entrou: ${p.mensagens}`);
      if (volta === "gateNewAccount") {
        assert.match(p.avisos[0], /sumiu ou está danificada/);
        assert.deepStrictEqual([p.pedidos.at(-1).substituir_conta, p.pedidos.at(-1).chave_perdida], [true, true]);
      }
      e.dentro = false; // saiu, sem recarregar a página
      await p.refreshAccountInfo();
      assert(p.entrada() && !p.saida(), `${situacao}/${volta}: a saída continuou depois de recuperar`);
      assert(!p.formNova().open && !p.$("#gate-new-password").value, "sobrou o formulário preenchido");
    }
  }

  { // conta que funciona: nunca aparece, nem com a senha errada
    const e = { chave: "ok", cadastro: true };
    const p = pagina(agente(e));
    await p.refreshAccountInfo(); assert(p.entrada() && !p.saida());
    await p.gateLogin(); assert(!p.saida());
    e.dentro = false; await p.refreshAccountInfo(); assert(!p.saida());
    // Trocar uma conta que funciona usa o aviso dela, com o conselho do backup.
    p.$("#setup-username").value = "b"; await p.setupRegister();
    assert.match(p.avisos[0], /já tem uma conta/); assert(!("chave_perdida" in p.pedidos.at(-1)));
  }

  { // a página ficou com a situação antiga: o Agent recusa e a saída some
    const e = { chave: "ausente", cadastro: true };
    const p = pagina(agente(e));
    await p.refreshAccountInfo(); e.chave = "ok"; preenche(p);
    await p.gateNewAccount();
    assert(!e.trocas && !p.saida() && /funcionando/.test(p.mensagens.at(-1)), "trocou uma conta que funciona");
  }

  { // entrar avisa a falta da chave mesmo quando a consulta não diz (painel pela rede)
    const p = pagina((rota) => rota === "me" ? [200, { has_account: true, logged_in: false }] : [409, { error: "x", chave_ausente: true }]);
    await p.refreshAccountInfo(); assert(!p.saida());
    await p.gateLogin(); assert(p.saida());
    await p.refreshAccountInfo(); assert(p.saida(), "a consulta sem a situação escondeu a saída");
  }

  { // chave sem cadastro: aviso próprio, na tela de cadastro
    const e = { chave: "sem_cadastro", cadastro: false };
    const p = pagina(agente(e));
    await p.refreshAccountInfo();
    assert(!p.entrada() && !p.saida() && p.$("#setup-orphan-key").style.display === "block" && p.$("#setup-import-file").closest().open);
    assert(!p.convida(), "convidou a criar conta com a chave de outra no computador");
    p.aceita = false; await p.setupRegister();
    assert.match(p.avisos[0], /não o cadastro dela/); assert(!e.trocas);
    p.aceita = true; await p.setupRegister();
    assert(e.trocas === 1 && !("chave_perdida" in p.pedidos.at(-1)) && p.$("#setup-orphan-key").style.display === "none");
  }
  { // o Agent não deixa certeza de que falta a conta: esperar, nunca convidar a criar outra
    const cai = () => { throw new TypeError("Failed to fetch"); };
    const falhas = {
      "rede": cai,
      "Forbidden": () => [403, "Forbidden"],
      "erro com JSON": () => [500, { has_account: false, setup_required: true }],
      "texto": () => [200, "<html>"],
      "null": () => [200, null],
      "vazio": () => [200, {}],
      "sem setup_required": () => [200, { ok: true, has_account: false, logged_in: false }],
      "serviço indisponível": () => [200, { ok: true, logged_in: false, setup_required: false, conta_indisponivel: true, error: "serviço de conta indisponível" }],
      "indisponível, no formato antigo": () => [200, { ok: true, logged_in: false, has_account: false, setup_required: true, error: "serviço de conta indisponível", conta_indisponivel: true }],
    };
    for (const [nome, falha] of Object.entries(falhas)) {
      for (const inicio of ["bootAccountGate", "refreshAccountInfo"]) {
        // Quem já estava dentro, ou quem está abrindo a janela; o Agent volta depois de 30 tentativas.
        const e = { chave: "ok", cadastro: true, dentro: true };
        const bom = agente(e);
        let faltam = inicio === "bootAccountGate" ? 30 : 0;
        const p = pagina((rota, corpo) => (rota === "me" && faltam-- > 0 ? falha() : bom(rota, corpo)));
        if (inicio === "refreshAccountInfo") { await p.refreshAccountInfo(); assert.equal(p.tela(), "painel"); faltam = 30; }
        const fim = p[inicio]();
        await new Promise((r) => setTimeout(r, 5));
        assert.equal(p.tela(), "wait", `${nome}/${inicio}: mostrou ${p.tela()}`);
        const texto = p.$("#setup-wait-msg").textContent;
        if (/indisponível/.test(nome)) assert.match(texto, /serviço de conta indisponível.*Tentando de novo/i, nome);
        else assert.equal(texto, "Não foi possível consultar a conta. Tentando de novo…", nome);
        await fim;
        for (let i = 0; i < 200 && p.tela() === "wait"; i++) await new Promise((r) => setTimeout(r, 2));
        assert.equal(p.tela(), "painel", `${nome}/${inicio}: não voltou sozinho`);
        const antes = p.esperas; await new Promise((r) => setTimeout(r, 20));
        assert.equal(p.esperas, antes, `${nome}/${inicio}: continuou perguntando depois de saber`);
      }
    }
  }
  { // pela rede, sem ter entrado: pede a senha, não uma conta nova
    const p = pagina(() => [200, { ok: true, has_account: true, logged_in: false, setup_required: false, login_required: true, locked: true }]);
    await p.refreshAccountInfo(); assert.equal(p.tela(), "login");
  }
  { // chave sem cadastro, vista pela rede, onde o Agent não fala da chave
    const p = pagina(() => [200, { ok: true, has_account: false, logged_in: false, setup_required: false }]);
    await p.refreshAccountInfo(); assert(p.tela() === "register" && !p.convida());
  }

  { // computador novo: nenhum aviso
    const p = pagina(agente({ cadastro: false }));
    await p.bootAccountGate(); assert(p.convida()); await p.setupRegister();
    assert(p.avisos.length === 0 && p.$("#setup-orphan-key").style.display === "none");
  }
  console.log("ok");
})().catch((e) => { console.error(e.message); process.exit(1); });
